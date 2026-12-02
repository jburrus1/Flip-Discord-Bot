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

func syncChannelMessages(dg *discordgo.Session, channelID, checkpointPath string, savedAuthors map[string]struct{}) error {
	checkpoint, err := os.ReadFile(checkpointPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	messages, err := GetMessagesAfter(dg, channelID, string(checkpoint))
	if err != nil {
		return fmt.Errorf("fetching history after checkpoint %q: %w", checkpoint, err)
	}
	log.Printf("Message sync for channel %s fetched %d messages after checkpoint %q", channelID, len(messages), checkpoint)

	for batch := range slices.Chunk(messages, messageBatchSize) {
		lastID := batch[len(batch)-1].ID
		records := make([]messageRecord, 0, len(batch))
		for _, message := range batch {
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
		if len(records) > 0 {
			result, err := postMessageBatch(records)
			if err != nil {
				return fmt.Errorf("posting %d messages through %s: %w", len(records), lastID, err)
			}
			log.Printf("Message sync for channel %s through %s: sent %d, inserted %d, already stored %d",
				channelID, lastID, len(records), result.Inserted, result.Skipped)
		}
		if err := writeMessageCheckpoint(checkpointPath, lastID); err != nil {
			return fmt.Errorf("saving checkpoint %s: %w", lastID, err)
		}
	}
	return nil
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

// GetMessagesAfter returns channel history after afterID, oldest first.
func GetMessagesAfter(s *discordgo.Session, channelID string, afterID string) ([]*discordgo.Message, error) {
	const pageSize = 100
	var allMessages []*discordgo.Message
	beforeID := ""

	// Page backwards so a full newest-first page cannot skip older messages.
	for {
		page, err := s.ChannelMessages(channelID, pageSize, beforeID, "", "")
		if err != nil {
			return nil, err
		}
		reachedCheckpoint := false
		for _, message := range page {
			if compareMessageIDs(message.ID, afterID) <= 0 {
				reachedCheckpoint = true
				break
			}
			allMessages = append(allMessages, message)
		}
		if reachedCheckpoint || len(page) == 0 {
			break
		}
		beforeID = page[len(page)-1].ID
	}

	slices.Reverse(allMessages)
	return allMessages, nil
}

func compareMessageIDs(a, b string) int {
	// Discord snowflakes are decimal strings. Compare lengths first for numeric order.
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}
