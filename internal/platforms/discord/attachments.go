package discord

import (
	"encoding/base64"
	"io"
	"log"
	"net/http"
	"path"
	"strings"

	"github.com/alex0esc/ceres/internal/artifacts"
	"github.com/alex0esc/ceres/internal/task"
	"github.com/alex0esc/ceres/internal/tools"
	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/bwmarrin/discordgo"
)

// maxDiscordImageBytes bounds images that are buffered in memory as base64.
// Ordinary files never hit this limit: they are streamed into artifacts.
const maxDiscordImageBytes = 20 << 20

type attachmentInputs struct {
	Images []task.ImageInput
	Files  []task.FileInput
}

// downloadAttachments splits incoming Discord attachments into images and
// ordinary files. Images are read into memory (bounded) and travel in the
// history entry; everything else is streamed straight from Discord's HTTP
// response into the artifact store, so even large files are never buffered.
func (d *Discord) downloadAttachments(agnt handles.AgentHandle, attachments []*discordgo.MessageAttachment) attachmentInputs {
	var out attachmentInputs
	if len(attachments) == 0 || agnt == nil {
		return out
	}

	for _, att := range attachments {
		if att == nil || att.URL == "" {
			continue
		}
		resp, err := http.Get(att.URL)
		if err != nil {
			log.Printf("discord: failed to download attachment %q: %v", att.Filename, err)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			log.Printf("discord: attachment %q returned status %d", att.Filename, resp.StatusCode)
			continue
		}

		filename := discordFilename(att.Filename)
		// Image mode off: stream images into artifacts like any other file.
		if isImageAttachment(att) && agnt.ImageMode() {
			data, err := io.ReadAll(io.LimitReader(resp.Body, maxDiscordImageBytes+1))
			resp.Body.Close()
			if err != nil || len(data) > maxDiscordImageBytes {
				log.Printf("discord: image %q is too large or unreadable: %v", filename, err)
				continue
			}
			mimeType := tools.DetectImageMimeType(filename, data)
			if mimeType == "" {
				log.Printf("discord: unsupported image type for %q", filename)
				continue
			}
			out.Images = append(out.Images, task.ImageInput{
				Base64Image: base64.StdEncoding.EncodeToString(data),
				MimeType:    mimeType,
			})
			continue
		}

		token, size, err := artifacts.Store(agnt.Name(), resp.Body)
		resp.Body.Close()
		if err != nil {
			log.Printf("discord: failed to store attachment %q: %v", filename, err)
			continue
		}
		out.Files = append(out.Files, task.FileInput{Token: token, Filename: filename, Size: size})
	}
	return out
}

// isImageAttachment trusts Discord's content type first and falls back to the
// filename extension, so images are recognised even with a generic MIME type.
func isImageAttachment(att *discordgo.MessageAttachment) bool {
	if strings.HasPrefix(att.ContentType, "image/") {
		return true
	}
	return tools.DetectImageMimeType(att.Filename, nil) != ""
}

func discordFilename(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	if name == "" || name == "." || name == "/" {
		return "file"
	}
	return name
}
