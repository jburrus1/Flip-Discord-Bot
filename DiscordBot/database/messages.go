package database

import (
	"bytes"
	"discord-bot/discord"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/bwmarrin/discordgo"
)

func SyncMessagesDb(dg *discordgo.Session, serverId string) {
	channels, err := discord.GetChannels(dg, serverId)
	if err != nil {
		log.Println(err)
		return
	}

	recent := GetMostRecentMessage(dg, serverId)
	afterId := ""
	if recent != nil {
		afterId = recent.ID
	}

	var records []messageRecord
	for _, channel := range channels {
		if channel.Type != discordgo.ChannelTypeGuildText {
			continue
		}
		messages, err := GetMessagesAfter(dg, channel.ID, afterId)
		if err != nil {
			continue
		}
		for _, message := range messages {
			if record, ok := newMessageRecord(message); ok {
				records = append(records, record)
			}
		}
	}
	if len(records) == 0 {
		return
	}

	body, err := json.Marshal(records)
	if err != nil {
		log.Println(err)
		return
	}
	resp, err := http.Post(os.Getenv("BACKEND_URL")+"/api/Messages/bulk", "application/json", bytes.NewReader(body))
	if err != nil {
		log.Println(err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		responseBody, _ := io.ReadAll(resp.Body)
		log.Printf("Failed to save %d messages for server %s: %s - %s", len(records), serverId, resp.Status, responseBody)
	}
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

func GetMessagesAfter(s *discordgo.Session, channelID string, afterID string) ([]*discordgo.Message, error) {
	var allMessages []*discordgo.Message

	for {
		messages, err := s.ChannelMessages(
			channelID, 100, "", afterID, "",
		)
		if err != nil {
			return nil, err
		}

		if len(messages) == 0 {
			break
		}

		allMessages = append(allMessages, messages...)

		// Discord returns messages newest first.
		// Advance to the newest message in this batch.
		afterID = messages[0].ID

		if len(messages) < 100 {
			break
		}
	}

	return allMessages, nil
}
