// Package viewimage implements a middleware that renders image files for the
// agent.  When a user message contains image file references or when tool
// output references an image, this middleware base64-encodes the image and
// injects it as an image content block so the model's vision capabilities
// can process it.
package viewimage

import (
	"context"
	"encoding/base64"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
)

// Sandbox resolves file paths from thread-specific sandbox directories.
type Sandbox interface {
	ThreadDir(threadID string) string
}

// Config controls the view image middleware.
type Config struct {
	Enabled       bool
	MaxImageSize  int64 // Max image file size in bytes (0 = no limit)
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		Enabled:      true,
		MaxImageSize: 20 * 1024 * 1024, // 20MB
	}
}

// Middleware renders images for the agent's vision context.
type Middleware struct {
	cfg     Config
	sandbox Sandbox
}

// New creates a new view image middleware.
func New(cfg Config, sandbox Sandbox) *Middleware {
	return &Middleware{cfg: cfg, sandbox: sandbox}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "view_image" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// BeforeAgent scans user messages for image references and injects image blocks.
func (m *Middleware) BeforeAgent(ctx context.Context, s state.State) (*state.StateUpdate, error) {
	if m.sandbox == nil {
		return nil, nil
	}

	var updatedMessages []message.Message
	modified := false

	for _, msg := range s.Messages {
		if msg.Role != "user" {
			updatedMessages = append(updatedMessages, msg)
			continue
		}

		// Check for image references in text.
		text := msg.Text()
		images := m.extractImageRefs(text)
		if len(images) == 0 {
			updatedMessages = append(updatedMessages, msg)
			continue
		}

		// Inject image content blocks.
		threadID, _ := s.Private["thread_id"].(string)
		dir := m.sandbox.ThreadDir(threadID)

		var blocks []message.ContentBlock
		// Keep the text content.
		blocks = append(blocks, message.TextBlock(text))
		for _, imgName := range images {
			imgPath := filepath.Join(dir, imgName)
			data, err := os.ReadFile(imgPath)
			if err != nil {
				slog.Warn("view_image: failed to read image", "path", imgPath, "error", err)
				continue
			}
			if m.cfg.MaxImageSize > 0 && int64(len(data)) > m.cfg.MaxImageSize {
				slog.Warn("view_image: image too large", "path", imgPath, "size", len(data))
				continue
			}
			mimeType := imageMimeType(imgName)
			encoded := base64.StdEncoding.EncodeToString(data)
			blocks = append(blocks, message.ImageContentBlock(mimeType, encoded))
		}

		// Construct a user message with multi-content blocks (text + images).
		userMsg := message.Message{
			Role:    "user",
			Content: blocks,
		}
		userMsg.ID = msg.ID
		updatedMessages = append(updatedMessages, userMsg)
		modified = true
	}

	if modified {
		return &state.StateUpdate{Messages: updatedMessages}, nil
	}
	return nil, nil
}

// extractImageRefs finds image file references in message text.
// Looks for patterns like: [image: filename.png] or {"type":"image","filename":"..."}
func (m *Middleware) extractImageRefs(text string) []string {
	var images []string
	seen := make(map[string]bool)

	// Pattern 1: [image: filename]
	for _, match := range extractBracketImages(text) {
		if !seen[match] && isImageExt(match) {
			images = append(images, match)
			seen[match] = true
		}
	}

	// Pattern 2: {"type":"image","filename":"..."}
	for _, match := range extractJSONImages(text) {
		if !seen[match] && isImageExt(match) {
			images = append(images, match)
			seen[match] = true
		}
	}

	return images
}

func extractBracketImages(text string) []string {
	var images []string
	prefix := "[image: "
	for {
		idx := strings.Index(text, prefix)
		if idx == -1 {
			break
		}
		rest := text[idx+len(prefix):]
		end := strings.Index(rest, "]")
		if end == -1 {
			break
		}
		images = append(images, strings.TrimSpace(rest[:end]))
		text = rest[end+1:]
	}
	return images
}

func extractJSONImages(text string) []string {
	var images []string
	pattern := `"type":"image"`
	for {
		idx := strings.Index(text, pattern)
		if idx == -1 {
			break
		}
		// Find filename in the same JSON object.
		filenameKey := `"filename"`
		fi := strings.Index(text[idx:], filenameKey)
		if fi == -1 || fi > 200 {
			text = text[idx+len(pattern):]
			continue
		}
		// Extract the value.
		afterKey := text[idx+fi+len(filenameKey):]
		colon := strings.Index(afterKey, ":")
		if colon == -1 || colon > 5 {
			text = text[idx+len(pattern):]
			continue
		}
		afterColon := afterKey[colon+1:]
		afterColon = strings.TrimSpace(afterColon)
		if len(afterColon) == 0 || afterColon[0] != '"' {
			text = text[idx+len(pattern):]
			continue
		}
		endQuote := strings.Index(afterColon[1:], `"`)
		if endQuote == -1 {
			text = text[idx+len(pattern):]
			continue
		}
		images = append(images, afterColon[1:endQuote+1])
		text = text[idx+len(pattern):]
	}
	return images
}

// isImageExt returns true for common image file extensions.
func isImageExt(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	imageExts := map[string]bool{
		".png": true, ".jpg": true, ".jpeg": true, ".gif": true,
		".webp": true, ".bmp": true, ".svg": true, ".ico": true,
		".tiff": true, ".tif": true,
	}
	return imageExts[ext]
}

// imageMimeType returns the MIME type for common image extensions.
func imageMimeType(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".svg":
		return "image/svg+xml"
	case ".bmp":
		return "image/bmp"
	default:
		return "application/octet-stream"
	}
}

// Compile-time interface checks.
var (
	_ hook.BeforeAgent = (*Middleware)(nil)
	_ hook.Hook        = (*Middleware)(nil)
	_ hook.HookEnabled = (*Middleware)(nil)
)
