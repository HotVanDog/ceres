package discord

import (
	"fmt"
	"log"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/alex0esc/ceres/internal/artifacts"
	"github.com/alex0esc/ceres/internal/history"
	"github.com/alex0esc/ceres/internal/task"
	"github.com/alex0esc/ceres/internal/tools"
	"github.com/bwmarrin/discordgo"
)

func (d *Discord) handleMessage(s *discordgo.Session, m *discordgo.MessageCreate) {
	// ignore the bot's own messages
	if m.Author.ID == s.State.User.ID {
		return
	}
	// only handle DMs (empty GuildID = direct message, not a server message)
	if m.GuildID != "" {
		return
	}
	// only allow the configured user to talk to the bot
	if d.userID == "" || m.Author.ID != d.userID {
		return
	}
	// show typing indicator while the task is being processed
	stopTyping := make(chan struct{})
	go func() {
		ticker := time.NewTicker(8 * time.Second)
		defer ticker.Stop()
		// send it once immediately, then keep refreshing every 8s
		_ = s.ChannelTyping(m.ChannelID)
		for {
			select {
			case <-ticker.C:
				_ = s.ChannelTyping(m.ChannelID)
			case <-stopTyping:
				return
			}
		}
	}()
	// all commands go through Discord's native slash commands (interactions)
	agent, ok := d.currentAgent()
	if !ok {
		close(stopTyping)
		return
	}

	attachments := d.downloadAttachments(agent, m.Attachments)

	tsk := task.TaskAskSingle(task.Prompt{
		Text:   m.Content,
		Images: attachments.Images,
		Files:  attachments.Files,
	}, d.messageTimeout)
	resultChs := agent.SubmitTasks([]task.Task{tsk})
	result := <-resultChs[0]
	close(stopTyping)
	if result.Err != nil {
		slog.Error("discord: error while processing message", "agent", agent.Name(), "error", result.Err)
		s.ChannelMessageSend(m.ChannelID, fmt.Sprintf("Error: %v", result.Err))
		return
	}

	filtered := result.Response.Filter(history.EntryTypeAssistant)
	reply := filtered.String()

	// Artifacts created by tools during this answer are attached to the reply
	// as native Discord files, the same way discord_msg sends sandbox files.
	// Files the user uploaded themselves are not sent back.
	files, handles := d.replyFiles(agent.Name(), *result.Response)
	defer func() {
		for _, handle := range handles {
			_ = handle.Close()
		}
	}()

	if len(files) == 0 {
		if err := tools.SendChunked(s, m.ChannelID, reply); err != nil {
			log.Printf("discord: failed to send reply: %v", err)
		}
	} else if len(reply) <= 2000 {
		_, err := s.ChannelMessageSendComplex(m.ChannelID, &discordgo.MessageSend{
			Content: reply,
			Files:   files,
		})
		if err != nil {
			log.Printf("discord: failed to send reply with files: %v\n", err)
		}
	} else {
		// MessageSend has a 2000 character limit; send the text chunked and
		// the files in a separate message.
		if err := tools.SendChunked(s, m.ChannelID, reply); err != nil {
			log.Printf("discord: failed to send reply: %v", err)
		}
		if _, err := s.ChannelMessageSendComplex(m.ChannelID, &discordgo.MessageSend{Files: files}); err != nil {
			log.Printf("discord: failed to send files: %v\n", err)
		}
	}
}

// fileTokens collects artifacts referenced by the answer's entries, keyed by
// token. AskStream captures tool-created user entries there, not the user's
// own prompt.
func fileTokens(hist history.History) map[string]history.File {
	out := make(map[string]history.File)
	for _, entry := range hist.Entries {
		for _, file := range entry.Files {
			if file.Token != "" {
				out[file.Token] = file
			}
		}
	}
	return out
}

// replyFiles opens the artifacts of one answer as readers for Discord. Files
// larger than maxFileSize are skipped, mirroring the discord_msg tool's limit.
// The returned handles belong to the caller and must be closed after sending.
func (d *Discord) replyFiles(agentName string, answer history.History) ([]*discordgo.File, []*os.File) {
	files := make([]*discordgo.File, 0)
	handles := make([]*os.File, 0)

	tokens := make([]string, 0, len(answer.Entries))
	byToken := fileTokens(answer)
	for token := range byToken {
		tokens = append(tokens, token)
	}
	slices.Sort(tokens)

	for _, token := range tokens {
		handle, err := artifacts.Open(agentName, token)
		if err != nil {
			log.Printf("discord: failed to open artifact %q: %v\n", token, err)
			continue
		}
		info, err := handle.Stat()
		if err != nil || info.IsDir() || info.Size() > d.maxFileSize {
			_ = handle.Close()
			log.Printf("discord: skipping artifact %q (unreadable or too large)\n", token)
			continue
		}
		name := byToken[token].Filename
		if name == "" {
			name = token
		}
		files = append(files, &discordgo.File{Name: name, Reader: handle})
		handles = append(handles, handle)
	}
	return files, handles
}
