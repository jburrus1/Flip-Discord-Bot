package database

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

type messageSyncTestTransport func(http.ResponseWriter, *http.Request)

func (transport messageSyncTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response := httptest.NewRecorder()
	transport(response, request)
	return response.Result(), nil
}

func TestPostMessageBatch(t *testing.T) {
	t.Setenv("BACKEND_URL", "http://backend.test")
	originalClient := messageSyncClient
	t.Cleanup(func() { messageSyncClient = originalClient })

	timestamp := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	records := []messageRecord{
		{ID: "301", AuthorID: "200", ChannelID: "100", Content: "first", Timestamp: timestamp},
		{ID: "302", AuthorID: "201", ChannelID: "100", Content: "second", Timestamp: timestamp},
	}
	wantPayload := []map[string]string{
		{"id": "301", "authorId": "200", "channelId": "100", "content": "first", "timestamp": "2026-12-01T12:00:00Z"},
		{"id": "302", "authorId": "201", "channelId": "100", "content": "second", "timestamp": "2026-12-01T12:00:00Z"},
	}

	tests := []struct {
		name    string
		status  int
		body    string
		want    messageBatchResult
		wantErr string
	}{
		{
			name:   "inserted and skipped counts",
			status: http.StatusOK,
			body:   `{"inserted":1,"skipped":1}`,
			want:   messageBatchResult{Inserted: 1, Skipped: 1},
		},
		{
			name:    "backend rejection",
			status:  http.StatusBadRequest,
			body:    "invalid message batch",
			wantErr: "400 Bad Request - invalid message batch",
		},
		{
			name:    "malformed success response",
			status:  http.StatusOK,
			body:    `{"inserted":`,
			wantErr: "unexpected EOF",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			messageSyncClient = &http.Client{Transport: messageSyncTestTransport(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.Method != http.MethodPost || r.URL.String() != "http://backend.test/api/Messages/bulk" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
				}
				if contentType := r.Header.Get("Content-Type"); contentType != "application/json" {
					t.Errorf("Content-Type = %q, want application/json", contentType)
				}
				var payload []map[string]string
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Errorf("decode request payload: %v", err)
				} else if !reflect.DeepEqual(payload, wantPayload) {
					t.Errorf("payload = %v, want %v", payload, wantPayload)
				}
				w.WriteHeader(test.status)
				w.Write([]byte(test.body))
			})}

			result, err := postMessageBatch(records)
			if requests != 1 {
				t.Errorf("sent %d requests, want 1", requests)
			}
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Errorf("error = %v, want %q", err, test.wantErr)
				}
				return
			}
			if err != nil || result != test.want {
				t.Errorf("result = %+v, error = %v, want %+v", result, err, test.want)
			}
		})
	}
}

func TestSyncChannelMessagesSavesHistoricalAuthors(t *testing.T) {
	const channelID = "100"
	author := &discordgo.User{ID: "200", Username: "historical-author"}
	failUserSave := true
	userPosts, messagePosts := 0, 0
	transport := messageSyncTestTransport(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/Users":
			userPosts++
			var user discordgo.User
			if err := json.NewDecoder(r.Body).Decode(&user); err != nil || user.ID != author.ID || user.Username != author.Username {
				t.Errorf("unexpected author payload: %v, %v", user, err)
			}
			if failUserSave {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusCreated)
		case "/api/Messages/bulk":
			messagePosts++
			var records []messageRecord
			if err := json.NewDecoder(r.Body).Decode(&records); err != nil || len(records) != 2 {
				t.Errorf("unexpected message payload: %v, %v", records, err)
			}
			if userPosts != 2 || failUserSave {
				t.Error("messages posted before author was saved")
			}
			json.NewEncoder(w).Encode(messageBatchResult{Inserted: len(records)})
		default:
			if r.URL.Query().Get("before") == "" {
				json.NewEncoder(w).Encode([]discordgo.Message{
					{ID: "302", ChannelID: channelID, Author: author, Content: "second"},
					{ID: "301", ChannelID: channelID, Author: author, Content: "first"},
				})
			} else {
				json.NewEncoder(w).Encode([]discordgo.Message{})
			}
		}
	})

	client := &http.Client{Transport: transport}
	originalClient := messageSyncClient
	messageSyncClient = client
	t.Cleanup(func() { messageSyncClient = originalClient })
	t.Setenv("BACKEND_URL", "http://backend.test")

	session, err := discordgo.New("")
	if err != nil {
		t.Fatal(err)
	}
	session.Client = client
	checkpoint := filepath.Join(t.TempDir(), channelID)
	savedAuthors := make(map[string]struct{})
	if err := syncChannelMessages(session, channelID, checkpoint, savedAuthors); err == nil {
		t.Fatal("expected author save failure")
	}
	if _, err := os.Stat(checkpoint); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checkpoint should not advance after author save failure: %v", err)
	}
	if messagePosts != 0 {
		t.Fatalf("got %d message posts after author save failure, want 0", messagePosts)
	}

	failUserSave = false
	if err := syncChannelMessages(session, channelID, checkpoint, savedAuthors); err != nil {
		t.Fatal(err)
	}
	if userPosts != 2 || messagePosts != 1 {
		t.Fatalf("got %d user posts and %d message posts, want 2 and 1", userPosts, messagePosts)
	}
	if data, err := os.ReadFile(checkpoint); err != nil || string(data) != "302" {
		t.Fatalf("checkpoint after retry = %q, %v, want 302", data, err)
	}
}
