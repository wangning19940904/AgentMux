// Package network is the Agent Network: cards, hub-to-hub links and
// directories. The design is docs/architecture/agent-network.md.
//
// This file is the part everything else stands on: a hub's keys, its id, and
// how documents are signed, checked and sealed.
package network

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/nacl/box"

	"github.com/wangning19940904/AgentMux/core"
)

// Identity is a hub's keys. The private halves never leave the hub.
type Identity struct {
	HubID       string
	SignPublic  ed25519.PublicKey
	signPrivate ed25519.PrivateKey
	BoxPublic   [32]byte
	boxPrivate  [32]byte
}

// ErrBadSignature means a document was not signed by the key it names.
var ErrBadSignature = errors.New("the signature does not match")

// GenerateIdentity makes a new hub identity.
func GenerateIdentity() (*Identity, error) {
	signPublic, signPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	boxPublic, boxPrivate, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &Identity{
		HubID: HubID(signPublic), SignPublic: signPublic, signPrivate: signPrivate,
		BoxPublic: *boxPublic, boxPrivate: *boxPrivate,
	}, nil
}

// HubID derives a hub's id from its signing key: the prefix and 16 lower-case
// base32 characters of the key's SHA-256.
func HubID(signPublic ed25519.PublicKey) string {
	sum := sha256.Sum256(signPublic)
	encoded := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:10])
	return core.HubIDPrefix + strings.ToLower(encoded)
}

// Fingerprint is a short form of a signing key for a person to compare.
func Fingerprint(signPublic ed25519.PublicKey) string {
	sum := sha256.Sum256(signPublic)
	encoded := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:15]))
	parts := make([]string, 0, 6)
	for len(encoded) > 0 {
		parts = append(parts, encoded[:4])
		encoded = encoded[4:]
	}
	return strings.Join(parts, "-")
}

// Stored returns the identity in the form the store keeps.
func (i *Identity) Stored() core.HubIdentityRecord {
	return core.HubIdentityRecord{
		HubID:       i.HubID,
		SignPublic:  encodeKey(i.SignPublic),
		SignPrivate: encodeKey(i.signPrivate),
		BoxPublic:   encodeKey(i.BoxPublic[:]),
		BoxPrivate:  encodeKey(i.boxPrivate[:]),
	}
}

// LoadIdentity rebuilds an identity from the store's form and checks that its
// parts belong together.
func LoadIdentity(stored core.HubIdentityRecord) (*Identity, error) {
	signPublic, err := decodeKey(stored.SignPublic, ed25519.PublicKeySize)
	if err != nil {
		return nil, fmt.Errorf("hub signing key: %w", err)
	}
	signPrivate, err := decodeKey(stored.SignPrivate, ed25519.PrivateKeySize)
	if err != nil {
		return nil, fmt.Errorf("hub signing key: %w", err)
	}
	boxPublic, err := decodeKey(stored.BoxPublic, 32)
	if err != nil {
		return nil, fmt.Errorf("hub box key: %w", err)
	}
	boxPrivate, err := decodeKey(stored.BoxPrivate, 32)
	if err != nil {
		return nil, fmt.Errorf("hub box key: %w", err)
	}
	identity := &Identity{HubID: stored.HubID, SignPublic: signPublic, signPrivate: signPrivate}
	copy(identity.BoxPublic[:], boxPublic)
	copy(identity.boxPrivate[:], boxPrivate)
	if !bytes.Equal(ed25519.PrivateKey(signPrivate).Public().(ed25519.PublicKey), signPublic) {
		return nil, errors.New("the hub's signing keys do not belong together")
	}
	if identity.HubID != HubID(signPublic) {
		return nil, errors.New("the hub id does not belong to the hub's signing key")
	}
	return identity, nil
}

// Descriptor describes the hub to other hubs.
func (i *Identity) Descriptor(name string, endpoints []string, issuedAt time.Time) core.HubDescriptor {
	if endpoints == nil {
		endpoints = []string{}
	}
	return core.HubDescriptor{
		HubID: i.HubID, Name: name, Endpoints: endpoints,
		SignKey: encodeKey(i.SignPublic), BoxKey: encodeKey(i.BoxPublic[:]), IssuedAt: issuedAt.UTC(),
	}
}

// CheckDescriptor checks that a descriptor's hub id belongs to its signing
// key and returns the keys.
func CheckDescriptor(descriptor core.HubDescriptor) (ed25519.PublicKey, *[32]byte, error) {
	signPublic, err := decodeKey(descriptor.SignKey, ed25519.PublicKeySize)
	if err != nil {
		return nil, nil, fmt.Errorf("the hub's signing key: %w", err)
	}
	boxBytes, err := decodeKey(descriptor.BoxKey, 32)
	if err != nil {
		return nil, nil, fmt.Errorf("the hub's box key: %w", err)
	}
	if descriptor.HubID != HubID(signPublic) {
		return nil, nil, errors.New("the hub id does not belong to the hub's signing key")
	}
	var boxPublic [32]byte
	copy(boxPublic[:], boxBytes)
	return signPublic, &boxPublic, nil
}

// Canonical is the form of a value that is signed: its JSON with object keys
// sorted and no insignificant space, so both hubs sign the same bytes
// whatever order their structs list fields in.
func Canonical(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var generic any
	if err := decoder.Decode(&generic); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(generic); err != nil {
		return nil, err
	}
	return bytes.TrimRight(out.Bytes(), "\n"), nil
}

// Sign signs the canonical form of a value and returns the signature in
// base64.
func (i *Identity) Sign(value any) (string, error) {
	payload, err := Canonical(value)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(i.signPrivate, payload)), nil
}

// Verify checks a base64 signature over the canonical form of a value.
func Verify(signPublic ed25519.PublicKey, value any, signature string) error {
	payload, err := Canonical(value)
	if err != nil {
		return err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signature))
	if err != nil || len(raw) != ed25519.SignatureSize || len(signPublic) != ed25519.PublicKeySize {
		return ErrBadSignature
	}
	if !ed25519.Verify(signPublic, payload, raw) {
		return ErrBadSignature
	}
	return nil
}

// Seal encrypts a body to a recipient hub's box key. Only that hub can open
// it; the sender is proved by the envelope's signature, not by the seal.
func Seal(recipient *[32]byte, body []byte) (string, error) {
	sealed, err := box.SealAnonymous(nil, body, recipient, rand.Reader)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// Open decrypts a body sealed to this hub.
func (i *Identity) Open(sealed string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sealed))
	if err != nil {
		return nil, errors.New("the sealed body is not base64")
	}
	body, ok := box.OpenAnonymous(nil, raw, &i.BoxPublic, &i.boxPrivate)
	if !ok {
		return nil, errors.New("the sealed body was not sealed to this hub")
	}
	return body, nil
}

// cardSigned is what a card document's signature covers.
type cardSigned struct {
	V    int                `json:"v"`
	Hub  core.HubDescriptor `json:"hub"`
	Card core.PublicCard    `json:"card"`
}

// SignCard makes the shared document of a card.
func (i *Identity) SignCard(hub core.HubDescriptor, card core.PublicCard) (core.CardDocument, error) {
	signature, err := i.Sign(cardSigned{V: core.CardDocumentVersion, Hub: hub, Card: card})
	if err != nil {
		return core.CardDocument{}, err
	}
	return core.CardDocument{V: core.CardDocumentVersion, Hub: hub, Card: card, Signature: signature}, nil
}

// VerifyCard checks a shared card: the hub id belongs to the hub's key, and
// that key signed the card.
func VerifyCard(document core.CardDocument) error {
	if document.V != core.CardDocumentVersion {
		return fmt.Errorf("card document version %d is not supported", document.V)
	}
	signPublic, _, err := CheckDescriptor(document.Hub)
	if err != nil {
		return err
	}
	return Verify(signPublic, cardSigned{V: document.V, Hub: document.Hub, Card: document.Card}, document.Signature)
}

// CardLink writes a card document as a link a person can paste.
func CardLink(document core.CardDocument) (string, error) {
	raw, err := json.Marshal(document)
	if err != nil {
		return "", err
	}
	return core.CardLinkPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

// ParseCard reads a card shared as a link or as JSON. It does not verify it.
func ParseCard(text string) (core.CardDocument, error) {
	text = strings.TrimSpace(text)
	var raw []byte
	if strings.HasPrefix(text, core.CardLinkPrefix) {
		decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(text, core.CardLinkPrefix))
		if err != nil {
			return core.CardDocument{}, errors.New("the card link is damaged")
		}
		raw = decoded
	} else {
		raw = []byte(text)
	}
	var document core.CardDocument
	if err := json.Unmarshal(raw, &document); err != nil {
		return core.CardDocument{}, errors.New("this is not a card")
	}
	return document, nil
}

// SignEnvelope returns the value of the envelope signature header.
func (i *Identity) SignEnvelope(envelope core.Envelope) (string, error) {
	signature, err := i.Sign(envelope)
	if err != nil {
		return "", err
	}
	return "ed25519=" + signature, nil
}

// VerifyEnvelope checks the envelope signature header against a hub's key.
func VerifyEnvelope(signPublic ed25519.PublicKey, envelope core.Envelope, header string) error {
	signature, found := strings.CutPrefix(strings.TrimSpace(header), "ed25519=")
	if !found {
		return ErrBadSignature
	}
	return Verify(signPublic, envelope, signature)
}

func encodeKey(key []byte) string { return base64.StdEncoding.EncodeToString(key) }

func decodeKey(value string, size int) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil {
		return nil, errors.New("is not base64")
	}
	if len(raw) != size {
		return nil, fmt.Errorf("has %d bytes, not %d", len(raw), size)
	}
	return raw, nil
}
