package wechat

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// Media travels through WeChat's CDN, encrypted with AES-128-ECB (PKCS#7)
// under a per-file key. Inbound items carry the key and a download
// parameter; outbound files are encrypted here, uploaded to a URL from
// getuploadurl, and sent as an item naming the CDN's download parameter.

// DefaultCDNBaseURL is WeChat's media CDN, used when iLink gives no full URL.
const DefaultCDNBaseURL = "https://novac2c.cdn.weixin.qq.com/c2c"

const (
	// maxInboundMediaBytes bounds what is downloaded for the agent; larger
	// files are named in the message instead.
	maxInboundMediaBytes = 50 << 20
	// maxOutboundMediaBytes bounds a file the agent sends, as the plugin does.
	maxOutboundMediaBytes = 100 << 20
	mediaTimeout          = 60 * time.Second
	uploadAttempts        = 3

	// getuploadurl media types.
	uploadImage = 1
	uploadFile  = 3
)

// ReplyImage implements core.ChannelImageReplier.
func (p *Platform) ReplyImage(ctx context.Context, msg *core.Message, fileName string, data []byte) error {
	if strings.TrimSpace(fileName) == "" {
		fileName = "image.png"
	}
	return p.replyMedia(ctx, msg, fileName, data, true)
}

// ReplyFile implements core.ChannelFileReplier. Images go out as pictures
// and everything else, video included, as a file the user can save.
func (p *Platform) ReplyFile(ctx context.Context, msg *core.Message, fileName string, data []byte) error {
	if strings.TrimSpace(fileName) == "" {
		fileName = "attachment.bin"
	}
	return p.replyMedia(ctx, msg, fileName, data, isImageName(fileName))
}

func (p *Platform) replyMedia(ctx context.Context, msg *core.Message, fileName string, data []byte, asImage bool) error {
	if msg == nil || strings.TrimSpace(msg.ChatID) == "" {
		return errors.New("wechat: empty user id")
	}
	if len(data) == 0 {
		return errors.New("wechat: empty file")
	}
	if len(data) > maxOutboundMediaBytes {
		return fmt.Errorf("wechat: %s is %d MiB; WeChat files are limited to %d MiB", fileName, len(data)>>20, maxOutboundMediaBytes>>20)
	}
	user := strings.TrimSpace(msg.ChatID)
	mediaType := uploadFile
	if asImage {
		mediaType = uploadImage
	}
	uploaded, err := p.uploadMedia(ctx, user, mediaType, data)
	if err != nil {
		return err
	}
	media := &cdnMedia{
		EncryptQueryParam: uploaded.downloadParam,
		// The plugin sends base64 of the hex key, not of the raw bytes.
		AESKey:      base64.StdEncoding.EncodeToString([]byte(hex.EncodeToString(uploaded.key))),
		EncryptType: 1,
	}
	item := wireItem{Type: itemFile, FileItem: &fileItem{
		Media: media, FileName: filepath.Base(fileName), Len: strconv.Itoa(len(data)),
	}}
	if asImage {
		item = wireItem{Type: itemImage, ImageItem: &imageItem{Media: media, MidSize: uploaded.cipherSize}}
	}
	_, err = p.api.sendItem(ctx, user, p.state.contextToken(user), item)
	if SessionExpired(err) {
		p.markHealth(core.ChannelStateError, "WeChat login expired; scan the QR code again in the channel settings")
	}
	return err
}

type uploadedMedia struct {
	downloadParam string
	key           []byte
	cipherSize    int64
}

// uploadMedia encrypts data under a fresh key and uploads it to the CDN.
func (p *Platform) uploadMedia(ctx context.Context, user string, mediaType int, data []byte) (uploadedMedia, error) {
	key := make([]byte, 16)
	fileKey := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		return uploadedMedia{}, err
	}
	if _, err := rand.Read(fileKey); err != nil {
		return uploadedMedia{}, err
	}
	ciphertext, err := encryptECB(data, key)
	if err != nil {
		return uploadedMedia{}, err
	}
	sum := md5.Sum(data)
	target, err := p.api.uploadURL(ctx, uploadRequest{
		FileKey:     hex.EncodeToString(fileKey),
		MediaType:   mediaType,
		ToUserID:    user,
		RawSize:     int64(len(data)),
		RawFileMD5:  hex.EncodeToString(sum[:]),
		FileSize:    int64(len(ciphertext)),
		NoNeedThumb: true,
		AESKey:      hex.EncodeToString(key),
	}, p.cdnBaseURL)
	if err != nil {
		return uploadedMedia{}, err
	}
	param, err := p.postToCDN(ctx, target, ciphertext)
	if err != nil {
		return uploadedMedia{}, err
	}
	return uploadedMedia{downloadParam: param, key: key, cipherSize: int64(len(ciphertext))}, nil
}

// postToCDN uploads ciphertext, retrying server errors, and returns the
// download parameter the CDN answers with in x-encrypted-param.
func (p *Platform) postToCDN(ctx context.Context, target string, ciphertext []byte) (string, error) {
	var lastErr error
	for attempt := 1; attempt <= uploadAttempts; attempt++ {
		param, retry, err := p.postToCDNOnce(ctx, target, ciphertext)
		if err == nil {
			return param, nil
		}
		lastErr = err
		if !retry || ctx.Err() != nil {
			break
		}
		if attempt < uploadAttempts && !p.sleep(ctx, time.Duration(attempt)*time.Second) {
			break
		}
	}
	return "", lastErr
}

func (p *Platform) postToCDNOnce(ctx context.Context, target string, ciphertext []byte) (param string, retry bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, mediaTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(ciphertext))
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := p.api.http.Do(req)
	if err != nil {
		return "", true, fmt.Errorf("wechat cdn upload: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	reason := resp.Header.Get("x-error-message")
	if reason == "" {
		reason = resp.Status
	}
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		return "", false, fmt.Errorf("wechat cdn upload: %s", reason)
	}
	if resp.StatusCode != http.StatusOK {
		return "", true, fmt.Errorf("wechat cdn upload: %s", reason)
	}
	param = resp.Header.Get("x-encrypted-param")
	if param == "" {
		return "", true, errors.New("wechat cdn upload: response has no x-encrypted-param")
	}
	return param, false, nil
}

type uploadRequest struct {
	FileKey     string `json:"filekey"`
	MediaType   int    `json:"media_type"`
	ToUserID    string `json:"to_user_id"`
	RawSize     int64  `json:"rawsize"`
	RawFileMD5  string `json:"rawfilemd5"`
	FileSize    int64  `json:"filesize"`
	NoNeedThumb bool   `json:"no_need_thumb"`
	AESKey      string `json:"aeskey"`
}

// uploadURL asks iLink where to upload one encrypted file.
func (c *client) uploadURL(ctx context.Context, req uploadRequest, cdnBase string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	body := map[string]any{
		"filekey": req.FileKey, "media_type": req.MediaType, "to_user_id": req.ToUserID,
		"rawsize": req.RawSize, "rawfilemd5": req.RawFileMD5, "filesize": req.FileSize,
		"no_need_thumb": req.NoNeedThumb, "aeskey": req.AESKey, "base_info": defaultBaseInfo(),
	}
	var out struct {
		Ret           int    `json:"ret"`
		ErrMsg        string `json:"errmsg"`
		UploadParam   string `json:"upload_param"`
		UploadFullURL string `json:"upload_full_url"`
	}
	if err := c.post(ctx, "ilink/bot/getuploadurl", body, &out); err != nil {
		return "", err
	}
	if out.Ret != 0 {
		return "", &apiError{Op: "getuploadurl", Code: out.Ret, Message: out.ErrMsg}
	}
	if full := strings.TrimSpace(out.UploadFullURL); full != "" {
		return full, checkMediaURL(full)
	}
	if out.UploadParam == "" {
		return "", errors.New("wechat getuploadurl: no upload url")
	}
	return strings.TrimRight(cdnBase, "/") + "/upload?encrypted_query_param=" + url.QueryEscape(out.UploadParam) +
		"&filekey=" + url.QueryEscape(req.FileKey), nil
}

// inboundMedia is one media item of an inbound message that the agent
// should receive as a file.
type inboundMedia struct {
	kind  string // "image" or "file"
	name  string
	media *cdnMedia
	// hexKey is image_item.aeskey, preferred for images.
	hexKey string
	// declared is the size the message claims, when it says.
	declared int64
}

func mediaOf(item wireItem, index int) (inboundMedia, bool) {
	switch item.Type {
	case itemImage:
		if item.ImageItem == nil || !hasLocation(item.ImageItem.Media) {
			return inboundMedia{}, false
		}
		return inboundMedia{kind: "image", name: fmt.Sprintf("image-%d.jpg", index), media: item.ImageItem.Media, hexKey: item.ImageItem.AESKey}, true
	case itemFile:
		if item.FileItem == nil || !hasLocation(item.FileItem.Media) {
			return inboundMedia{}, false
		}
		size, _ := strconv.ParseInt(item.FileItem.Len, 10, 64)
		return inboundMedia{kind: "file", name: safeFileName(item.FileItem.FileName, fmt.Sprintf("file-%d.bin", index)), media: item.FileItem.Media, declared: size}, true
	case itemVideo:
		if item.VideoItem == nil || !hasLocation(item.VideoItem.Media) {
			return inboundMedia{}, false
		}
		return inboundMedia{kind: "file", name: fmt.Sprintf("video-%d.mp4", index), media: item.VideoItem.Media}, true
	}
	return inboundMedia{}, false
}

func hasLocation(m *cdnMedia) bool {
	return m != nil && (m.EncryptQueryParam != "" || m.FullURL != "")
}

// downloadAttachments saves the message's media under dir and returns them
// as agent attachments, plus notes for the ones that could not be fetched.
func (p *Platform) downloadAttachments(ctx context.Context, m *wireMessage) ([]core.AgentAttachment, []string) {
	var out []core.AgentAttachment
	var notes []string
	dir := ""
	for i, item := range m.ItemList {
		media, ok := mediaOf(item, i+1)
		if !ok {
			continue
		}
		label := describeItem(item)
		if media.declared > maxInboundMediaBytes {
			notes = append(notes, fmt.Sprintf("%s 超过 %d MiB，未下载", label, maxInboundMediaBytes>>20))
			continue
		}
		data, err := p.downloadMedia(ctx, media)
		if err != nil {
			p.log.Warn("wechat media download", "kind", media.kind, "err", err)
			notes = append(notes, fmt.Sprintf("%s 下载失败：%v", label, err))
			continue
		}
		if dir == "" {
			dir = filepath.Join(p.filesDir(), safeFileName(m.FromUserID, "user"), safeFileName(firstNonEmpty(m.MessageID.String(), m.ClientID, strconv.FormatInt(p.now().UnixNano(), 10)), "message"))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				notes = append(notes, fmt.Sprintf("%s 保存失败：%v", label, err))
				dir = ""
				continue
			}
		}
		name := media.name
		if media.kind == "image" {
			name = strings.TrimSuffix(name, filepath.Ext(name)) + imageExtension(data)
		}
		path := filepath.Join(dir, fmt.Sprintf("%02d-%s", i+1, name))
		if err := os.WriteFile(path, data, 0o600); err != nil {
			notes = append(notes, fmt.Sprintf("%s 保存失败：%v", label, err))
			continue
		}
		out = append(out, core.AgentAttachment{
			Kind: media.kind, Name: name, MIMEType: mimeFor(name, data), Path: path,
		})
	}
	return out, notes
}

// downloadMedia fetches and decrypts one CDN object.
func (p *Platform) downloadMedia(ctx context.Context, media inboundMedia) ([]byte, error) {
	key, err := mediaKey(media)
	if err != nil {
		return nil, err
	}
	target := strings.TrimSpace(media.media.FullURL)
	if target == "" {
		target = strings.TrimRight(p.cdnBaseURL, "/") + "/download?encrypted_query_param=" + url.QueryEscape(media.media.EncryptQueryParam)
	} else if err := checkMediaURL(target); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, mediaTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.api.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cdn %s", resp.Status)
	}
	// Ciphertext is at most one block longer than the plaintext.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxInboundMediaBytes+aes.BlockSize+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxInboundMediaBytes+aes.BlockSize {
		return nil, fmt.Errorf("larger than %d MiB", maxInboundMediaBytes>>20)
	}
	if key == nil {
		// An image without any key is served in the clear.
		return body, nil
	}
	return decryptECB(body, key)
}

// mediaKey decodes an item's AES key. Images may carry it as hex in
// image_item.aeskey; media.aes_key is base64 of either the 16 raw bytes or
// their 32-character hex. Only images may come without one.
func mediaKey(media inboundMedia) ([]byte, error) {
	if media.hexKey != "" {
		key, err := hex.DecodeString(media.hexKey)
		if err != nil || len(key) != 16 {
			return nil, errors.New("bad image aeskey")
		}
		return key, nil
	}
	if media.media.AESKey == "" {
		if media.kind == "image" {
			return nil, nil
		}
		return nil, errors.New("no aes key")
	}
	decoded, err := base64.StdEncoding.DecodeString(media.media.AESKey)
	if err != nil {
		return nil, errors.New("bad aes_key")
	}
	if len(decoded) == 16 {
		return decoded, nil
	}
	if len(decoded) == 32 {
		if key, err := hex.DecodeString(string(decoded)); err == nil {
			return key, nil
		}
	}
	return nil, fmt.Errorf("aes_key decodes to %d bytes", len(decoded))
}

// checkMediaURL accepts only http(s) URLs for media iLink points at.
func checkMediaURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return fmt.Errorf("wechat: refusing media URL %q", raw)
	}
	return nil
}

func encryptECB(plaintext, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	pad := aes.BlockSize - len(plaintext)%aes.BlockSize
	out := make([]byte, len(plaintext)+pad)
	copy(out, plaintext)
	for i := len(plaintext); i < len(out); i++ {
		out[i] = byte(pad)
	}
	for i := 0; i < len(out); i += aes.BlockSize {
		block.Encrypt(out[i:i+aes.BlockSize], out[i:i+aes.BlockSize])
	}
	return out, nil
}

func decryptECB(ciphertext, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, errors.New("ciphertext is not whole AES blocks")
	}
	out := make([]byte, len(ciphertext))
	for i := 0; i < len(out); i += aes.BlockSize {
		block.Decrypt(out[i:i+aes.BlockSize], ciphertext[i:i+aes.BlockSize])
	}
	pad := int(out[len(out)-1])
	if pad == 0 || pad > aes.BlockSize || pad > len(out) {
		return nil, errors.New("bad padding; wrong key?")
	}
	for _, b := range out[len(out)-pad:] {
		if int(b) != pad {
			return nil, errors.New("bad padding; wrong key?")
		}
	}
	return out[:len(out)-pad], nil
}

func (p *Platform) filesDir() string {
	if p.mediaDir != "" {
		return p.mediaDir
	}
	return filepath.Join(os.TempDir(), "agentmux-wechat-files")
}

// safeFileName keeps a sender-chosen name to one plain path segment.
func safeFileName(raw, fallback string) string {
	name := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == 0 || r < 32 || r == ':' {
			return '_'
		}
		return r
	}, filepath.Base(strings.TrimSpace(raw)))
	if name == "" || name == "." || name == ".." {
		return fallback
	}
	if r := []rune(name); len(r) > 120 {
		ext := filepath.Ext(name)
		name = string(r[:120-len([]rune(ext))]) + ext
	}
	return name
}

func imageExtension(data []byte) string {
	switch http.DetectContentType(data) {
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/bmp":
		return ".bmp"
	}
	return ".jpg"
}

func mimeFor(name string, data []byte) string {
	if byExt := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); byExt != "" {
		return byExt
	}
	return http.DetectContentType(data)
}

func isImageName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		return true
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
