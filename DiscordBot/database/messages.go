package database

import (
	"bytes"
	"discord-bot/discord"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

const messageBatchSize = 500

var messageSyncMu sync.Mutex
var messageSyncClient = &http.Client{Timeout: 30 * time.Second}

func SyncMessagesDb(dg *discordgo.Session, serverID string) {
	messageSyncMu.Lock()
	defer messageSyncMu.Unlock()

	channels, err := discord.GetChannels(dg, serverID)
	if err != nil {
		log.Printf("Failed to list channels for server %s: %v", serverID, err)
		return
	}

	checkpointDir := os.Getenv("MESSAGE_SYNC_CHECKPOINT_DIR")
	if checkpointDir == "" {
		checkpointDir = filepath.Join(os.TempDir(), "flip-message-sync")
	}
	if err := os.MkdirAll(checkpointDir, 0700); err != nil {
		log.Printf("Failed to create message checkpoint directory: %v", err)
		return
	}

	savedAuthors := make(map[string]struct{})
	for _, channel := range channels {
		if channel.Type != discordgo.ChannelTypeGuildText {
			continue
		}
		checkpointPath := filepath.Join(checkpointDir, channel.ID)
		if err := syncChannelMessages(dg, channel.ID, checkpointPath, savedAuthors); err != nil {
			log.Printf("Failed to sync messages for channel %s: %v", channel.ID, err)
		}
	}
}

// While a scan is in progress, the checkpoint file also holds its newest
// message and the exclusive cursor for the next page. A completed scan is
// stored as a plain message ID, the same format used by earlier versions.
type messageScanProgress struct {
	Checkpoint string `json:"checkpoint"`
	NewestID   string `json:"newestId"`
	BeforeID   string `json:"beforeId"`
}

func syncChannelMessages(dg *discordgo.Session, channelID, checkpointPath string, savedAuthors map[string]struct{}) error {
	data, err := os.ReadFile(checkpointPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	var progress messageScanProgress
	if bytes.HasPrefix(data, []byte("{")) {
		if err := json.Unmarshal(data, &progress); err != nil {
			return fmt.Errorf("reading history progress: %w", err)
		}
	} else {
		progress.Checkpoint = string(data)
	}

	beforeID := progress.BeforeID
	batch := make([]*discordgo.Message, 0, messageBatchSize)
	fetched := 0
	insertedTotal := 0
	for {
		page, err := fetchMessageHistoryPage(dg, channelID, beforeID)
		if err != nil {
			return fmt.Errorf("fetching history before %q: %w", beforeID, err)
		}
		reachedCheckpoint := false
		for _, message := range page {
			if compareMessageIDs(message.ID, progress.Checkpoint) <= 0 {
				reachedCheckpoint = true
				break
			}
			if progress.NewestID == "" {
				progress.NewestID = message.ID
			}
			batch = append(batch, message)
			fetched++
			if len(batch) == messageBatchSize {
				if err := saveHistoryBatch(channelID, batch, savedAuthors, &insertedTotal); err != nil {
					return err
				}
				progress.BeforeID = message.ID
				data, err := json.Marshal(progress)
				if err != nil {
					return err
				}
				if err := writeMessageCheckpoint(checkpointPath, string(data)); err != nil {
					return fmt.Errorf("saving history cursor %s: %w", progress.BeforeID, err)
				}
				clear(batch)
				batch = batch[:0]
			}
		}
		if len(page) == 0 && progress.NewestID != "" {
			// Discord can also return an empty page when access is revoked.
			// Preserve progress if we cannot confirm access at the end of a scan.
			if botID := messageSyncBotID(dg); botID != "" {
				permissions, err := dg.UserChannelPermissions(botID, channelID)
				if err != nil {
					return fmt.Errorf("checking permissions after empty history page: %w", err)
				}
				const required = discordgo.PermissionViewChannel | discordgo.PermissionReadMessageHistory
				if permissions&required != required {
					return errors.New("channel history permissions are missing")
				}
			}
		}
		if reachedCheckpoint || len(page) == 0 {
			break
		}
		beforeID = page[len(page)-1].ID
	}

	log.Printf("Message sync for channel %s fetched %d messages after checkpoint %q", channelID, fetched, progress.Checkpoint)
	if progress.NewestID == "" {
		if progress.Checkpoint == "" {
			logEmptyChannelHistory(dg, channelID)
		}
		return nil
	}
	if len(batch) > 0 {
		if err := saveHistoryBatch(channelID, batch, savedAuthors, &insertedTotal); err != nil {
			return err
		}
	}
	if err := writeMessageCheckpoint(checkpointPath, progress.NewestID); err != nil {
		return fmt.Errorf("saving checkpoint %s: %w", progress.NewestID, err)
	}
	return nil
}

func saveHistoryBatch(channelID string, batch []*discordgo.Message, savedAuthors map[string]struct{}, insertedTotal *int) error {
	oldestID := batch[len(batch)-1].ID
	records := make([]messageRecord, 0, len(batch))
	for _, message := range slices.Backward(batch) {
		record, ok := newMessageRecord(message)
		if !ok {
			continue
		}
		if _, saved := savedAuthors[record.AuthorID]; !saved {
			if err := saveDiscordUser(messageSyncClient, message.Author); err != nil {
				return fmt.Errorf("saving author %s for message %s: %w", record.AuthorID, record.ID, err)
			}
			savedAuthors[record.AuthorID] = struct{}{}
		}
		records = append(records, record)
	}
	if len(records) == 0 {
		return nil
	}
	result, err := postMessageBatch(records)
	if err != nil {
		return fmt.Errorf("posting %d messages down to %s: %w", len(records), oldestID, err)
	}
	*insertedTotal += result.Inserted
	log.Printf("Message sync for channel %s down to %s: sent %d, inserted %d, already stored %d, total inserted this run %d",
		channelID, oldestID, len(records), result.Inserted, result.Skipped, *insertedTotal)
	return nil
}

func messageSyncBotID(dg *discordgo.Session) string {
	dg.State.RLock()
	defer dg.State.RUnlock()
	if dg.State.User == nil {
		return ""
	}
	return dg.State.User.ID
}

func logEmptyChannelHistory(dg *discordgo.Session, channelID string) {
	botID := messageSyncBotID(dg)
	if botID == "" {
		log.Printf("Discord returned empty history for channel %s; bot identity unavailable", channelID)
		return
	}

	permissions, err := dg.UserChannelPermissions(botID, channelID)
	if err != nil {
		log.Printf("Discord returned empty history for channel %s; could not resolve permissions for bot %s: %v", channelID, botID, err)
		return
	}
	log.Printf("Discord returned empty history for channel %s; bot %s effective permissions: View Channel=%t, Read Message History=%t",
		channelID, botID, permissions&discordgo.PermissionViewChannel != 0, permissions&discordgo.PermissionReadMessageHistory != 0)
}

func writeMessageCheckpoint(path, messageID string) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".checkpoint-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())

	_, writeErr := file.WriteString(messageID)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

type messageBatchResult struct {
	Inserted int `json:"inserted"`
	Skipped  int `json:"skipped"`
}

func postMessageBatch(records []messageRecord) (messageBatchResult, error) {
	var result messageBatchResult
	body, err := json.Marshal(records)
	if err != nil {
		return result, err
	}
	resp, err := messageSyncClient.Post(os.Getenv("BACKEND_URL")+"/api/Messages/bulk", "application/json", bytes.NewReader(body))
	if err != nil {
		return result, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		responseBody, _ := io.ReadAll(resp.Body)
		return result, fmt.Errorf("%s - %s", resp.Status, responseBody)
	}
	err = json.NewDecoder(resp.Body).Decode(&result)
	return result, err
}

type messageRecord struct {
	ID        string    `json:"id"`
	AuthorID  string    `json:"authorId"`
	ChannelID string    `json:"channelId"`
	Content   string    `json:"content"`
	Timestamp time.Time `json:"timestamp"`
}

func newMessageRecord(message *discordgo.Message) (messageRecord, bool) {
	if message == nil || message.Author == nil || message.Content == "" {
		return messageRecord{}, false
	}

	return messageRecord{
		ID:        message.ID,
		AuthorID:  message.Author.ID,
		ChannelID: message.ChannelID,
		Content:   message.Content,
		Timestamp: message.Timestamp.UTC(),
	}, true
}

func SaveMessage(message *discordgo.Message) {
	record, ok := newMessageRecord(message)
	if !ok {
		return
	}
	log.Println("Saving message: " + message.Content)

	body, err := json.Marshal(record)
	if err != nil {
		log.Println(err)
		return
	}
	resp, err := http.Post(os.Getenv("BACKEND_URL")+"/api/Messages", "application/json", bytes.NewReader(body))
	if err != nil {
		log.Println(err)
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		responseBody, _ := io.ReadAll(resp.Body)

		log.Printf(
			"Failed to save message %s: %s - %s",
			message.ID,
			resp.Status,
			string(responseBody),
		)
	}
	resp.Body.Close()
}

func GetMostRecentMessage(dg *discordgo.Session, serverID string) *discordgo.Message {
	resp, err := http.Get(os.Getenv("BACKEND_URL") + "/api/messages/recent/" + serverID)
	if err != nil {
		log.Println(err)
		return nil
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		responseBody, _ := io.ReadAll(resp.Body)
		log.Printf(
			"Failed to get most recent message for server %s: %s - %s",
			serverID,
			resp.Status,
			string(responseBody),
		)
		return nil
	}

	var message discordgo.Message
	if err := json.NewDecoder(resp.Body).Decode(&message); err != nil {
		log.Println(err)
		return nil
	}

	return &message
}

func fetchMessageHistoryPage(s *discordgo.Session, channelID, beforeID string) ([]*discordgo.Message, error) {
	endpoint := discordgo.EndpointChannelMessages(channelID)
	query := url.Values{"limit": {"100"}}
	if beforeID != "" {
		query.Set("before", beforeID)
	}
	body, err := s.RequestWithBucketID(http.MethodGet, endpoint+"?"+query.Encode(), nil, endpoint)
	if err != nil {
		return nil, err
	}

	// Decode only backfill fields so newer components can't block history sync.
	var page []struct {
		ID        string          `json:"id"`
		ChannelID string          `json:"channel_id"`
		Author    *discordgo.User `json:"author"`
		Content   string          `json:"content"`
		Timestamp time.Time       `json:"timestamp"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, err
	}
	messages := make([]*discordgo.Message, 0, len(page))
	for _, message := range page {
		messages = append(messages, &discordgo.Message{
			ID:        message.ID,
			ChannelID: message.ChannelID,
			Author:    message.Author,
			Content:   message.Content,
			Timestamp: message.Timestamp,
		})
	}
	return messages, nil
}

func compareMessageIDs(a, b string) int {
	// Discord snowflakes are decimal strings. Compare lengths first for numeric order.
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}
