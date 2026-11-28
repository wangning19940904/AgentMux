package network

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
)

// Directories (design §7). A directory is an AgentMux server that lists the
// cards hubs publish to it and answers search. This file holds what both
// sides speak: the paths, the bodies, and how a hub signs what it sends.
//
// Every request a hub makes of a directory is a SignedRequest: a small
// wrapper naming the hub, a fresh request id, the time, the method and path
// it is meant for, and the payload. The hub signs the wrapper's canonical
// JSON with its key and sends the signature in core.EnvelopeSignatureHeader.
// The directory checks it against the key the hub joined with, refuses a
// wrapper whose time is off by more than core.EnvelopeClockSkew, and refuses
// a request id it has seen, so a captured request cannot be sent again or
// pointed at another route. A write carries the wrapper as its body; a
// search, being a GET, carries it base64url-encoded in
// DirectoryRequestHeader.

// Paths a directory serves on the network listener.
const (
	HubPath              = "/network/v1/hub" // served by every hub (package A)
	DirectoryHubsPath    = "/network/v1/directory/hubs"
	DirectoryCardsPath   = "/network/v1/directory/cards"
	DirectoryReportsPath = "/network/v1/directory/reports"
)

const (
	// SignedRequestVersion is the version of the signed wrapper.
	SignedRequestVersion = 1
	// DirectoryRequestHeader carries a GET's signed wrapper, base64url
	// without padding.
	DirectoryRequestHeader = "X-AgentMux-Request"
	// maxSignedRequestBytes bounds a signed request's body.
	maxSignedRequestBytes = 256 << 10
	// maxCardDocumentBytes bounds one published card.
	maxCardDocumentBytes = 64 << 10
)

// SignedRequest is what a hub signs for every request it makes of a
// directory.
type SignedRequest struct {
	V         int       `json:"v"`
	HubID     string    `json:"hub_id"`
	RequestID string    `json:"request_id"`
	SentAt    time.Time `json:"sent_at"`
	// Method and Path name the route the request is for, so a signature for
	// one route is worth nothing on another. Path has no query; a search
	// carries its query in the payload.
	Method  string          `json:"method"`
	Path    string          `json:"path"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// NewSignedRequest wraps a payload for one route and signs it. It returns
// the wrapper and the value of the signature header.
func (i *Identity) NewSignedRequest(method, path string, payload any, now time.Time) (SignedRequest, string, error) {
	request := SignedRequest{
		V: SignedRequestVersion, HubID: i.HubID, RequestID: "req_" + uuid.NewString(),
		SentAt: now.UTC(), Method: method, Path: path,
	}
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return SignedRequest{}, "", err
		}
		request.Payload = raw
	}
	signature, err := i.Sign(request)
	if err != nil {
		return SignedRequest{}, "", err
	}
	return request, "ed25519=" + signature, nil
}

// VerifySignedRequest checks the signature header over a wrapper against a
// hub's key.
func VerifySignedRequest(signPublic ed25519.PublicKey, request SignedRequest, header string) error {
	signature, found := strings.CutPrefix(strings.TrimSpace(header), "ed25519=")
	if !found {
		return ErrBadSignature
	}
	return Verify(signPublic, request, signature)
}

// ReadSignedRequest takes the signed wrapper off an HTTP request: from the
// body, or for a GET from DirectoryRequestHeader. It reports false when a
// GET carries none. It checks the wrapper's shape and that it names this
// route; it does not check the signature or the time.
func ReadSignedRequest(r *http.Request) (SignedRequest, bool, error) {
	var raw []byte
	if r.Method == http.MethodGet {
		header := strings.TrimSpace(r.Header.Get(DirectoryRequestHeader))
		if header == "" {
			return SignedRequest{}, false, nil
		}
		decoded, err := base64.RawURLEncoding.DecodeString(header)
		if err != nil {
			return SignedRequest{}, true, errors.New("the signed request header is not base64url")
		}
		raw = decoded
	} else {
		body, err := io.ReadAll(io.LimitReader(r.Body, maxSignedRequestBytes+1))
		if err != nil {
			return SignedRequest{}, true, err
		}
		if len(body) > maxSignedRequestBytes {
			return SignedRequest{}, true, errors.New("the request is too large")
		}
		raw = body
	}
	var request SignedRequest
	if err := json.Unmarshal(raw, &request); err != nil {
		return SignedRequest{}, true, errors.New("the request is not a signed request")
	}
	switch {
	case request.V != SignedRequestVersion:
		return request, true, fmt.Errorf("signed request version %d is not supported", request.V)
	case !core.IsHubID(request.HubID):
		return request, true, errors.New("the request names no hub")
	case strings.TrimSpace(request.RequestID) == "" || len(request.RequestID) > 128:
		return request, true, errors.New("the request has no usable id")
	case request.Method != r.Method:
		return request, true, errors.New("the request was signed for another method")
	case request.Path == "" || !strings.HasSuffix(r.URL.Path, request.Path):
		// A suffix, so a directory behind a proxy that adds a prefix still
		// matches.
		return request, true, errors.New("the request was signed for another route")
	}
	return request, true, nil
}

// encodeSignedRequestHeader writes a GET's wrapper for DirectoryRequestHeader.
func encodeSignedRequestHeader(request SignedRequest) (string, error) {
	raw, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// DirectoryJoin is the payload of a join.
type DirectoryJoin struct {
	Descriptor core.HubDescriptor `json:"descriptor"`
	Invite     string             `json:"invite,omitempty"`
}

// DirectoryJoinReply answers a join. The directory signs it, so the joining
// hub learns that the key it pinned belongs to the server that admitted it.
type DirectoryJoinReply struct {
	Status    string             `json:"status"` // "joined"
	Directory core.HubDescriptor `json:"directory"`
	HubID     string             `json:"hub_id"`
	JoinedAt  time.Time          `json:"joined_at"`
}

// DirectoryPublish is the payload of a publish: the card document exactly as
// its hub signed it.
type DirectoryPublish struct {
	Document json.RawMessage `json:"document"`
}

// DirectoryReportBody is the payload of a report about a card or, with no
// handle, a hub.
type DirectoryReportBody struct {
	HubID  string `json:"hub_id"`
	Handle string `json:"handle,omitempty"`
	Reason string `json:"reason"`
}

// DirectoryQuery is a search. Q's words must all appear in a card's name,
// description, skill names or tags; Skill in one of its skills. Hub and
// Handle pick exact cards. After is the Next of the previous page.
type DirectoryQuery struct {
	Q      string `json:"q,omitempty"`
	Skill  string `json:"skill,omitempty"`
	Hub    string `json:"hub,omitempty"`
	Handle string `json:"handle,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	After  string `json:"after,omitempty"`
}

// DirectoryListing is one card in a search reply, the document exactly as
// its hub signed it.
type DirectoryListing struct {
	HubID     string          `json:"hub_id"`
	Handle    string          `json:"handle"`
	Version   int             `json:"version"`
	Document  json.RawMessage `json:"document"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// DirectorySearchReply is a page of search results. The directory signs it;
// each document also carries its own hub's signature, which is what a
// client trusts about the card.
type DirectorySearchReply struct {
	Directory string             `json:"directory"` // the directory's hub id
	Cards     []DirectoryListing `json:"cards"`
	Next      string             `json:"next,omitempty"`
}

// DirectoryReply is the plain answer to a write, and the body of every
// refusal.
type DirectoryReply struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// DirectoryRefusal is a directory's refusal of a request, with its HTTP
// status.
type DirectoryRefusal struct {
	Status int
	Reason string
}

func (e *DirectoryRefusal) Error() string {
	if e.Reason == "" {
		return fmt.Sprintf("the directory refused the request (%d)", e.Status)
	}
	return "the directory refused the request: " + e.Reason
}

// IsDirectoryRefusal reports whether err is a directory's refusal, and
// returns it.
func IsDirectoryRefusal(err error) (*DirectoryRefusal, bool) {
	var refusal *DirectoryRefusal
	ok := errors.As(err, &refusal)
	return refusal, ok
}

// handlePattern is what a card handle may be (design §4.1).
var handlePattern = regexp.MustCompile(`^[a-z0-9-]{2,32}$`)

// ValidHandle reports whether a card handle is well formed.
func ValidHandle(handle string) bool { return handlePattern.MatchString(handle) }

// cardSearchText is the lower-case text a card is searched by: its name,
// description, and its skills' names and tags. skillText is what the skill
// filter matches: each skill's id, name and tags.
func cardSearchText(card core.PublicCard) (searchText, skillText string) {
	var search, skills []string
	search = append(search, card.Name, card.Description)
	for _, skill := range card.Skills {
		search = append(search, skill.Name)
		search = append(search, skill.Tags...)
		skills = append(skills, skill.ID, skill.Name)
		skills = append(skills, skill.Tags...)
	}
	return strings.ToLower(strings.Join(search, "\n")), strings.ToLower(strings.Join(skills, "\n"))
}

// compactJSON returns raw without insignificant space.
func compactJSON(raw []byte) ([]byte, error) {
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
