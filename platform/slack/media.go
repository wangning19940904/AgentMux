package slack

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	slackapi "github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"
	"github.com/wangning19940904/AgentMux/core"
)

const (
	maxInboundSlackFiles     = 16
	maxInboundSlackFileBytes = 25 << 20
	inboundDownloadTimeout   = 20 * time.Second
)

var feishuToSlackEmoji = map[string]string{
	"ok":        "ok_hand",
	"thumbsup":  "+1",
	"muscle":    "muscle",
	"thanks":    "pray",
	"done":      "white_check_mark",
	"eyes":      "eyes",
	"onit":      "hourglass_flowing_sand",
	"alarm":     "warning",
	"crossmark": "x",
}

func (platform *Platform) ReplyImage(ctx context.Context, msg *core.Message, fileName string, data []byte) error {
	if strings.TrimSpace(fileName) == "" {
		fileName = "image.png"
	}
	return platform.uploadChannelFile(ctx, msg, fileName, data)
}

func (platform *Platform) ReplyFile(ctx context.Context, msg *core.Message, fileName string, data []byte) error {
	if strings.TrimSpace(fileName) == "" {
		fileName = "attachment.bin"
	}
	return platform.uploadChannelFile(ctx, msg, fileName, data)
}

func (platform *Platform) uploadChannelFile(ctx context.Context, msg *core.Message, fileName string, data []byte) error {
	if msg == nil || msg.ChatID == "" {
		return fmt.Errorf("slack: empty chat id")
	}
	if len(data) == 0 {
		return fmt.Errorf("slack: empty file payload")
	}
	params := slackapi.UploadFileV2Parameters{
		Channel:         msg.ChatID,
		ThreadTimestamp: slackThreadTS(msg),
		Filename:        filepath.Base(fileName),
		Title:           filepath.Base(fileName),
		Reader:          bytes.NewReader(data),
		FileSize:        len(data),
	}
	if _, err := platform.slackAPI().UploadFileV2Context(ctx, params); err != nil {
		return fmt.Errorf("slack upload file: %w", err)
	}
	return nil
}

func (platform *Platform) AddReaction(ctx context.Context, msg *core.Message, emojiType string) (string, error) {
	if msg == nil {
		return "", fmt.Errorf("slack: empty message")
	}
	channelID, ts := platform.resolveReactionTarget(msg)
	if channelID == "" || ts == "" {
		return "", fmt.Errorf("slack: missing reaction target")
	}
	emoji := normalizeSlackEmoji(emojiType)
	if emoji == "" {
		return "", fmt.Errorf("slack: empty emoji name")
	}
	err := platform.slackAPI().AddReactionContext(ctx, emoji, slackapi.NewRefToMessage(channelID, ts))
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "already_reacted") {
		return "", fmt.Errorf("slack add reaction: %w", err)
	}
	return emoji, nil
}

func (platform *Platform) DeleteReaction(ctx context.Context, msg *core.Message, reactionID string) error {
	if msg == nil {
		return fmt.Errorf("slack: empty message")
	}
	channelID, ts := platform.resolveReactionTarget(msg)
	if channelID == "" || ts == "" {
		return fmt.Errorf("slack: missing reaction target")
	}
	emoji := normalizeSlackEmoji(reactionID)
	if emoji == "" {
		return nil
	}
	err := platform.slackAPI().RemoveReactionContext(ctx, emoji, slackapi.NewRefToMessage(channelID, ts))
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "no_reaction") {
		return fmt.Errorf("slack remove reaction: %w", err)
	}
	return nil
}

func (platform *Platform) resolveReactionTarget(msg *core.Message) (string, string) {
	channelID := strings.TrimSpace(msg.ChatID)
	rawID := firstNonEmpty(msg.SourceMessageID, msg.ID)
	refChannel, ts := parseMessageRef(rawID)
	if channelID == "" {
		channelID = refChannel
	}
	if channelID == "" && ts != "" {
		channelID = platform.lookupMessageChat(ts)
	}
	return channelID, ts
}

func normalizeSlackEmoji(emoji string) string {
	cleaned := strings.TrimSpace(emoji)
	cleaned = strings.Trim(cleaned, ":")
	lower := strings.ToLower(cleaned)
	if mapped, ok := feishuToSlackEmoji[lower]; ok {
		return mapped
	}
	return lower
}

func (platform *Platform) downloadInboundFiles(ctx context.Context, channelID, ts string, files []slackevents.File) ([]core.AgentAttachment, []string) {
	if len(files) == 0 {
		return nil, nil
	}
	attachments := make([]core.AgentAttachment, 0, min(len(files), maxInboundSlackFiles))
	var notes []string
	dirName := sanitizeFileSegment(channelID + "-" + ts)
	if dirName == "" {
		dirName = fmt.Sprintf("msg-%d", platform.now().UnixNano())
	}
	targetDir := filepath.Join(platform.filesDir(), dirName)
	dirCreated := false

	for index, file := range files {
		if index >= maxInboundSlackFiles {
			notes = append(notes, fmt.Sprintf("[Slack 附件超出上限（最多 %d 个），剩余 %d 个未下载]", maxInboundSlackFiles, len(files)-maxInboundSlackFiles))
			break
		}
		name := sanitizeSlackFilename(firstNonEmpty(file.Name, file.Title), file.Filetype, index+1)
		downloadURL := firstNonEmpty(file.URLPrivateDownload, file.URLPrivate)
		if downloadURL == "" {
			notes = append(notes, fmt.Sprintf("[Slack 附件 %s 缺少下载地址]", name))
			continue
		}
		if file.Size > maxInboundSlackFileBytes {
			notes = append(notes, fmt.Sprintf("[Slack 附件 %s 大小超过 25 MiB，未自动下载]", name))
			continue
		}
		if !dirCreated {
			if err := os.MkdirAll(targetDir, 0o700); err != nil {
				notes = append(notes, fmt.Sprintf("[Slack 附件 %s 保存目录创建失败：%v]", name, err))
				continue
			}
			dirCreated = true
		}
		localPath := filepath.Join(targetDir, fmt.Sprintf("%02d-%s", index+1, name))
		if err := platform.downloadSingleFile(ctx, downloadURL, localPath); err != nil {
			notes = append(notes, fmt.Sprintf("[Slack 附件 %s 下载失败（请确认已开通 files:read 权限）：%v]", name, err))
			continue
		}
		kind := "file"
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(file.Mimetype)), "image/") || isImageExtension(name) {
			kind = "image"
		}
		attachments = append(attachments, core.AgentAttachment{
			Kind:     kind,
			Name:     name,
			MIMEType: strings.TrimSpace(file.Mimetype),
			Path:     localPath,
		})
	}
	return attachments, notes
}

func (platform *Platform) downloadSingleFile(ctx context.Context, downloadURL, localPath string) error {
	downloadCtx, cancel := context.WithTimeout(ctx, inboundDownloadTimeout)
	defer cancel()
	file, err := os.OpenFile(localPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	limiter := &limitedWriter{writer: file, remaining: maxInboundSlackFileBytes}
	downloadErr := platform.slackAPI().GetFileContext(downloadCtx, downloadURL, limiter)
	closeErr := file.Close()
	if downloadErr != nil {
		_ = os.Remove(localPath)
		return downloadErr
	}
	if closeErr != nil {
		_ = os.Remove(localPath)
		return closeErr
	}
	return nil
}

type limitedWriter struct {
	writer    io.Writer
	remaining int64
}

func (lw *limitedWriter) Write(chunk []byte) (int, error) {
	if int64(len(chunk)) > lw.remaining {
		return 0, fmt.Errorf("file exceeds %d bytes", maxInboundSlackFileBytes)
	}
	written, err := lw.writer.Write(chunk)
	lw.remaining -= int64(written)
	return written, err
}

func sanitizeSlackFilename(rawName, fileType string, index int) string {
	base := filepath.Base(strings.TrimSpace(rawName))
	base = strings.Map(func(char rune) rune {
		if char == '/' || char == '\\' || char == 0 || char < 32 {
			return '_'
		}
		return char
	}, base)
	if base == "" || base == "." || base == ".." {
		base = fmt.Sprintf("file-%d", index)
		if ext := strings.TrimLeft(strings.TrimSpace(fileType), "."); ext != "" {
			base += "." + ext
		}
	}
	return base
}

func sanitizeFileSegment(raw string) string {
	return strings.Map(func(char rune) rune {
		switch {
		case char >= 'a' && char <= 'z':
			return char
		case char >= 'A' && char <= 'Z':
			return char
		case char >= '0' && char <= '9':
			return char
		case char == '-' || char == '_' || char == '.':
			return char
		default:
			return '_'
		}
	}, raw)
}

func isImageExtension(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".svg":
		return true
	default:
		return false
	}
}

func attachmentSummary(attachments []core.AgentAttachment) string {
	if len(attachments) == 0 {
		return ""
	}
	names := make([]string, 0, len(attachments))
	for _, attachment := range attachments {
		if attachment.Name != "" {
			names = append(names, attachment.Name)
		}
	}
	if len(names) == 0 {
		return fmt.Sprintf("[%d 个附件]", len(attachments))
	}
	return "[附件] " + strings.Join(names, ", ")
}
