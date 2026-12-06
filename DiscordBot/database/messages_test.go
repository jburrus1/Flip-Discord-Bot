package database

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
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
			} else if records[0].ID != "301" || records[1].ID != "302" || records[1].Content != "second" {
				t.Errorf("unexpected message order or content: %v", records)
			}
			if userPosts != 2 || failUserSave {
				t.Error("messages posted before author was saved")
			}
			json.NewEncoder(w).Encode(messageBatchResult{Inserted: len(records)})
		default:
			if r.URL.Query().Get("before") == "" {
				w.Write([]byte(`[
					{"id":"302","channel_id":"100","author":{"id":"200","username":"historical-author"},"content":"second","components":[{"type":20}]},
					{"id":"301","channel_id":"100","author":{"id":"200","username":"historical-author"},"content":"first"}
				]`))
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

func TestSyncChannelMessagesResumesBackwardScan(t *testing.T) {
	const channelID = "100"
	var requests []string
	var posted []string
	failSecondBatch := true
	transport := messageSyncTestTransport(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/Users":
			w.WriteHeader(http.StatusCreated)
		case "/api/Messages/bulk":
			var records []messageRecord
			if err := json.NewDecoder(r.Body).Decode(&records); err != nil || len(records) != messageBatchSize {
				t.Errorf("expected a full bulk batch, got %d records: %v", len(records), err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			requests = append(requests, "post")
			posted = append(posted, records[0].ID)
			if records[0].ID == "2" && failSecondBatch {
				failSecondBatch = false
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			json.NewEncoder(w).Encode(messageBatchResult{Inserted: len(records)})
		default:
			before := r.URL.Query().Get("before")
			requests = append(requests, before)
			next := 1002
			if before != "" {
				next, _ = strconv.Atoi(before)
			}
			page := make([]*discordgo.Message, 0, 100)
			for id := next - 1; id > 0 && len(page) < 100; id-- {
				page = append(page, &discordgo.Message{
					ID: strconv.Itoa(id), ChannelID: channelID, Content: "message",
					Author: &discordgo.User{ID: "200", Username: "author"},
				})
			}
			json.NewEncoder(w).Encode(page)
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
	// Start with the plain message ID format written by older versions.
	if err := os.WriteFile(checkpoint, []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := syncChannelMessages(session, channelID, checkpoint, make(map[string]struct{})); err == nil {
		t.Fatal("expected the second bulk POST to fail")
	}
	if len(requests) < 7 || requests[5] != "post" || requests[6] != "502" {
		t.Fatalf("first batch should post before fetching older pages, got %v", requests)
	}
	data, err := os.ReadFile(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	var progress messageScanProgress
	wantProgress := messageScanProgress{Checkpoint: "1", NewestID: "1001", BeforeID: "502"}
	if err := json.Unmarshal(data, &progress); err != nil || progress != wantProgress {
		t.Fatalf("progress = %+v, %v, want %+v", progress, err, wantProgress)
	}

	requests = nil
	if err := syncChannelMessages(session, channelID, checkpoint, make(map[string]struct{})); err != nil {
		t.Fatal(err)
	}
	if len(requests) == 0 || requests[0] != "502" {
		t.Fatalf("retry did not start at the saved cursor: %v", requests)
	}
	if want := []string{"502", "2", "2"}; !slices.Equal(posted, want) {
		t.Errorf("posted batch starts = %v, want %v", posted, want)
	}
	if data, err := os.ReadFile(checkpoint); err != nil || string(data) != "1001" {
		t.Fatalf("completed checkpoint = %q, %v, want 1001", data, err)
	}
}
