package database

import (
	"bytes"
	"discord-bot/discord"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"

	"github.com/bwmarrin/discordgo"
)

func SyncUsersDb(dg *discordgo.Session, guildID string) {
	members, err := discord.GetMembers(dg, guildID)
	if err != nil {
		log.Println(err)
		return
	}

	for _, member := range members {
		SaveUser(member)
		RegisterUserToServer(member, guildID)
	}
}

func SaveUser(member *discordgo.Member) {
	if member.User == nil {
		return
	}
	log.Println("Saving user:", member.User.Username)
	if err := saveDiscordUser(http.DefaultClient, member.User); err != nil {
		log.Printf("Failed to save user %s: %v", member.User.ID, err)
	}
}

func saveDiscordUser(client *http.Client, user *discordgo.User) error {
	body, err := json.Marshal(struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	}{
		ID:       user.ID,
		Username: user.Username,
	})
	if err != nil {
		return err
	}

	resp, err := client.Post(os.Getenv("BACKEND_URL")+"/api/Users", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		responseBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("%s - %s", resp.Status, responseBody)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}

func RegisterUserToServer(member *discordgo.Member, guildID string) {
	if member.User == nil {
		return
	}
	body, err := json.Marshal(struct {
		UserId string `json:"userId"`
	}{
		UserId: member.User.ID,
	})
	if err != nil {
		log.Println(err)
		return
	}
	resp, err := http.Post(os.Getenv("BACKEND_URL")+"/api/servers/"+guildID+"/users", "application/json", bytes.NewReader(body))
	if err != nil {
		log.Println(err)
		return
	}
	resp.Body.Close()
}
