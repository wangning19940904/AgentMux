package wechat

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

var pngBytes = []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("p", 40))

func mustEncrypt(t *testing.T, plaintext, key []byte) []byte {
	t.Helper()
	out, err := encryptECB(plaintext, key)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestECBRoundTripAndPadding(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 16)
	for _, n := range []int{0, 1, 15, 16, 17, 1000} {
		plain := bytes.Repeat([]byte{'a'}, n)
		cipher := mustEncrypt(t, plain, key)
		if want := (n + 1 + 15) / 16 * 16; len(cipher) != want {
			t.Fatalf("len(cipher) for %d = %d, want %d", n, len(cipher), want)
		}
		got, err := decryptECB(cipher, key)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("round trip %d: %v", n, err)
		}
	}
	if _, err := decryptECB(mustEncrypt(t, []byte("secret"), key), bytes.Repeat([]byte{8}, 16)); err == nil {
		t.Fatal("decrypting with the wrong key should fail the padding check")
	}
}

func TestMediaKeyFormats(t *testing.T) {
	raw := []byte("0123456789abcdef")
	hexKey := hex.EncodeToString(raw)
	for name, tc := range map[string]struct {
		media inboundMedia
		want  []byte
		fails bool
	}{
		"image hex aeskey": {media: inboundMedia{kind: "image", hexKey: hexKey, media: &cdnMedia{AESKey: "ignored"}}, want: raw},
		"base64 raw":       {media: inboundMedia{kind: "file", media: &cdnMedia{AESKey: base64.StdEncoding.EncodeToString(raw)}}, want: raw},
		"base64 of hex":    {media: inboundMedia{kind: "file", media: &cdnMedia{AESKey: base64.StdEncoding.EncodeToString([]byte(hexKey))}}, want: raw},
		"plain image":      {media: inboundMedia{kind: "image", media: &cdnMedia{}}, want: nil},
		"file without key": {media: inboundMedia{kind: "file", media: &cdnMedia{}}, fails: true},
		"bad length":       {media: inboundMedia{kind: "file", media: &cdnMedia{AESKey: base64.StdEncoding.EncodeToString([]byte("short"))}}, fails: true},
	} {
		got, err := mediaKey(tc.media)
		if tc.fails != (err != nil) || !bytes.Equal(got, tc.want) {
			t.Errorf("%s: key=%x err=%v", name, got, err)
		}
	}
}

func TestInboundImageAndFileBecomeAttachments(t *testing.T) {
	imageKey := []byte("image-key-16byte")
	fileKey := []byte("file--key-16byte")
	doc := []byte("%PDF-1.4 quarterly report")
	f := &fakeILink{t: t, cdn: map[string][]byte{
		"img-1":  mustEncrypt(t, pngBytes, imageKey),
		"file-1": mustEncrypt(t, doc, fileKey),
	}}
	f.updates = []string{`{"ret":0,"get_updates_buf":"c1","msgs":[{"message_id":42,"from_user_id":"owner@im.wechat","message_type":1,"context_token":"ctx",
		"item_list":[
			{"type":2,"image_item":{"aeskey":"` + hex.EncodeToString(imageKey) + `","media":{"encrypt_query_param":"img-1"}}},
			{"type":4,"file_item":{"file_name":"../报告.pdf","len":"25","media":{"encrypt_query_param":"file-1","aes_key":"` +
		base64.StdEncoding.EncodeToString([]byte(hex.EncodeToString(fileKey))) + `"}}},
			{"type":4,"file_item":{"file_name":"gone.zip","media":{"encrypt_query_param":"missing","aes_key":"` +
		base64.StdEncoding.EncodeToString(fileKey) + `"}}}
		]}]}`}
	p := newTestPlatform(t, f, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inbound := make(chan *core.Message, 1)
	go func() { _ = p.Start(ctx, inbound) }()
	msg := receive(t, inbound)
	cancel()

	if !strings.HasPrefix(msg.Text, "[图片]") || !strings.Contains(msg.Text, "[[文件] gone.zip 下载失败：cdn 404") {
		t.Fatalf("text = %q", msg.Text)
	}
	if len(msg.Attachments) != 2 {
		t.Fatalf("attachments = %+v", msg.Attachments)
	}
	img, file := msg.Attachments[0], msg.Attachments[1]
	if img.Kind != "image" || img.Name != "image-1.png" || img.MIMEType != "image/png" {
		t.Fatalf("image attachment = %+v", img)
	}
	if file.Kind != "file" || file.Name != "报告.pdf" || file.MIMEType != "application/pdf" {
		t.Fatalf("file attachment = %+v", file)
	}
	for _, tc := range []struct {
		att  core.AgentAttachment
		want []byte
	}{{img, pngBytes}, {file, doc}} {
		got, err := os.ReadFile(tc.att.Path)
		if err != nil || !bytes.Equal(got, tc.want) {
			t.Fatalf("%s content: %v", tc.att.Name, err)
		}
		if !strings.HasPrefix(tc.att.Path, p.mediaDir+string(filepath.Separator)) {
			t.Fatalf("saved outside the media dir: %s", tc.att.Path)
		}
		info, _ := os.Stat(tc.att.Path)
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %v", tc.att.Name, info.Mode())
		}
	}
}

func TestOversizedInboundFileIsNamedNotDownloaded(t *testing.T) {
	p := newTestPlatform(t, &fakeILink{t: t}, nil)
	atts, notes := p.downloadAttachments(context.Background(), &wireMessage{FromUserID: "owner@im.wechat", ItemList: []wireItem{
		{Type: itemFile, FileItem: &fileItem{FileName: "big.iso", Len: "999999999999", Media: &cdnMedia{EncryptQueryParam: "x", AESKey: "k"}}},
	}})
	if len(atts) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "big.iso 超过 50 MiB") {
		t.Fatalf("atts=%v notes=%v", atts, notes)
	}
}

func uploadedPlaintext(t *testing.T, f *fakeILink, req map[string]any, upload []byte) []byte {
	t.Helper()
	key, err := hex.DecodeString(req["aeskey"].(string))
	if err != nil || len(key) != 16 {
		t.Fatalf("aeskey = %v", req["aeskey"])
	}
	plain, err := decryptECB(upload, key)
	if err != nil {
		t.Fatal(err)
	}
	return plain
}

func TestReplyImageUploadsAndSendsAnImageItem(t *testing.T) {
	f := &fakeILink{t: t}
	p := newTestPlatform(t, f, nil)
	_ = p.state.setContextToken("owner@im.wechat", "ctx-7", p.now())
	if err := p.ReplyImage(context.Background(), &core.Message{ChatID: "owner@im.wechat"}, "chart.png", pngBytes); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.uploadReqs) != 1 || len(f.uploads) != 1 || len(f.sent) != 1 {
		t.Fatalf("requests: upload urls %d, uploads %d, sends %d", len(f.uploadReqs), len(f.uploads), len(f.sent))
	}
	req := f.uploadReqs[0]
	sum := md5.Sum(pngBytes)
	if req["media_type"] != float64(uploadImage) || req["to_user_id"] != "owner@im.wechat" ||
		req["rawsize"] != float64(len(pngBytes)) || req["rawfilemd5"] != hex.EncodeToString(sum[:]) ||
		req["filesize"] != float64(len(f.uploads[0])) || req["no_need_thumb"] != true || req["base_info"] == nil {
		t.Fatalf("getuploadurl = %v", req)
	}
	if !bytes.Equal(uploadedPlaintext(t, f, req, f.uploads[0]), pngBytes) {
		t.Fatal("uploaded ciphertext does not decrypt to the image")
	}
	sent := f.sent[0]
	if sent["context_token"] != "ctx-7" || sent["to_user_id"] != "owner@im.wechat" {
		t.Fatalf("send = %v", sent)
	}
	item := sent["item_list"].([]any)[0].(map[string]any)
	image := item["image_item"].(map[string]any)
	media := image["media"].(map[string]any)
	if item["type"] != float64(itemImage) || media["encrypt_query_param"] != "dl-1" || media["encrypt_type"] != float64(1) ||
		media["aes_key"] != base64.StdEncoding.EncodeToString([]byte(req["aeskey"].(string))) ||
		image["mid_size"] != float64(len(f.uploads[0])) {
		t.Fatalf("image item = %v", item)
	}
}

func TestReplyFileSendsAFileItemAndRetriesServerErrors(t *testing.T) {
	f := &fakeILink{t: t, uploadStatus: []int{500}, fullUpload: true}
	p := newTestPlatform(t, f, nil)
	data := []byte("col1,col2\n1,2\n")
	if err := p.ReplyFile(context.Background(), &core.Message{ChatID: "owner@im.wechat"}, "out/result.csv", data); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.uploads) != 1 || f.uploadReqs[0]["media_type"] != float64(uploadFile) {
		t.Fatalf("uploads=%d req=%v", len(f.uploads), f.uploadReqs)
	}
	if !bytes.Equal(uploadedPlaintext(t, f, f.uploadReqs[0], f.uploads[0]), data) {
		t.Fatal("uploaded ciphertext does not decrypt to the file")
	}
	item := f.sent[0]["item_list"].([]any)[0].(map[string]any)
	file := item["file_item"].(map[string]any)
	if item["type"] != float64(itemFile) || file["file_name"] != "result.csv" || file["len"] != "14" {
		t.Fatalf("file item = %v", item)
	}
}

func TestReplyFileSendsPicturesAsImagesAndStopsOnClientErrors(t *testing.T) {
	f := &fakeILink{t: t, uploadStatus: []int{403, 403}}
	p := newTestPlatform(t, f, nil)
	err := p.ReplyFile(context.Background(), &core.Message{ChatID: "owner@im.wechat"}, "photo.JPG", pngBytes)
	if err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("err = %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.uploadReqs[0]["media_type"] != float64(uploadImage) || len(f.uploadStatus) != 1 || len(f.sent) != 0 {
		t.Fatalf("a 4xx upload must not be retried or sent: req=%v left=%v sent=%d", f.uploadReqs[0], f.uploadStatus, len(f.sent))
	}
}

func TestReplyMediaRefusesEmptyAndOversizedFiles(t *testing.T) {
	p := newTestPlatform(t, &fakeILink{t: t}, nil)
	msg := &core.Message{ChatID: "owner@im.wechat"}
	if err := p.ReplyFile(context.Background(), msg, "a.txt", nil); err == nil {
		t.Fatal("empty file accepted")
	}
	if err := p.ReplyFile(context.Background(), msg, "a.bin", make([]byte, maxOutboundMediaBytes+1)); err == nil || !strings.Contains(err.Error(), "limited to 100 MiB") {
		t.Fatalf("oversized file: %v", err)
	}
}

func TestSafeFileName(t *testing.T) {
	for raw, want := range map[string]string{
		"../../etc/passwd": "passwd",
		"a\\b:c.txt":       "a_b_c.txt",
		"..":               "fallback",
		"":                 "fallback",
		"报告.pdf":           "报告.pdf",
	} {
		if got := safeFileName(raw, "fallback"); got != want {
			t.Errorf("safeFileName(%q) = %q, want %q", raw, got, want)
		}
	}
}
