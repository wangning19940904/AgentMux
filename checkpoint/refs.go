package checkpoint

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RefPrefix is AgentMux's own ref namespace. Nothing under it is a branch or
// a tag, so it never shows in `git branch`, `git status` or a push of
// branches; `git log --all` does list it.
const RefPrefix = "refs/agentmux/checkpoints/"

// Kinds of checkpoint.
const (
	KindTurn          = "turn"           // taken after a turn finished
	KindBeforeRestore = "before-restore" // taken before a restore, to undo it
)

// Checkpoint is one snapshot of a conversation's working tree.
type Checkpoint struct {
	ConversationID string    `json:"conversation_id"`
	Number         int       `json:"number"`
	Kind           string    `json:"kind"`
	Ref            string    `json:"ref"`
	Commit         string    `json:"commit"`
	Tree           string    `json:"tree"`
	Head           string    `json:"head,omitempty"`       // the commit checked out when it was taken
	Worktree       string    `json:"worktree"`             // the checkout it was taken in
	RestoreOf      int       `json:"restore_of,omitempty"` // before-restore: the checkpoint then restored
	CreatedAt      time.Time `json:"created_at"`
	// Skipped are untracked files the snapshot left out; SkippedMore counts
	// those past the ones listed.
	Skipped     []SkippedFile `json:"skipped,omitempty"`
	SkippedMore int           `json:"skipped_more,omitempty"`
	store       string
}

// SkippedFile is an untracked file a snapshot did not take, and why.
type SkippedFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size,omitempty"`
	Reason string `json:"reason"`
}

// Trailer keys in a checkpoint commit's message.
const (
	trailerKind         = "AgentMux-Kind"
	trailerConversation = "AgentMux-Conversation"
	trailerWorktree     = "AgentMux-Worktree"
	trailerStore        = "AgentMux-Store"
	trailerRestoreOf    = "AgentMux-Restore-Of"
	trailerSkipped      = "AgentMux-Skipped"
	trailerSkippedMore  = "AgentMux-Skipped-More"
)

const maxSkippedListed = 100

func (c Checkpoint) message() string {
	var b strings.Builder
	fmt.Fprintf(&b, "AgentMux checkpoint %d of conversation %s\n\n", c.Number, c.ConversationID)
	trailer := func(key, value string) { fmt.Fprintf(&b, "%s: %s\n", key, value) }
	trailer(trailerKind, c.Kind)
	trailer(trailerConversation, strconv.Quote(c.ConversationID))
	trailer(trailerWorktree, strconv.Quote(c.Worktree))
	if c.store != "" {
		trailer(trailerStore, c.store)
	}
	if c.RestoreOf > 0 {
		trailer(trailerRestoreOf, strconv.Itoa(c.RestoreOf))
	}
	for _, skipped := range c.Skipped {
		trailer(trailerSkipped, fmt.Sprintf("%d %s %s", skipped.Size, strconv.Quote(skipped.Reason), strconv.Quote(skipped.Path)))
	}
	if c.SkippedMore > 0 {
		trailer(trailerSkippedMore, strconv.Itoa(c.SkippedMore))
	}
	return b.String()
}

// parseMessage reads the trailers message wrote back into c.
func (c *Checkpoint) parseMessage(message string) {
	unquote := func(value string) string {
		if text, err := strconv.Unquote(value); err == nil {
			return text
		}
		return value
	}
	for _, line := range strings.Split(message, "\n") {
		key, value, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		switch key {
		case trailerKind:
			c.Kind = value
		case trailerConversation:
			c.ConversationID = unquote(value)
		case trailerWorktree:
			c.Worktree = unquote(value)
		case trailerStore:
			c.store = value
		case trailerRestoreOf:
			c.RestoreOf, _ = strconv.Atoi(value)
		case trailerSkippedMore:
			c.SkippedMore, _ = strconv.Atoi(value)
		case trailerSkipped:
			sizeText, rest, _ := strings.Cut(value, " ")
			size, _ := strconv.ParseInt(sizeText, 10, 64)
			reason, err := strconv.QuotedPrefix(rest)
			if err != nil {
				continue
			}
			c.Skipped = append(c.Skipped, SkippedFile{
				Size: size, Reason: unquote(reason), Path: unquote(strings.TrimSpace(rest[len(reason):])),
			})
		}
	}
}

var safeRefSegment = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// refDir is the ref directory of a conversation: its id when that is a safe
// ref name, otherwise a digest of it.
func refDir(conversationID string) string {
	if safeRefSegment.MatchString(conversationID) {
		return conversationID
	}
	sum := sha256.Sum256([]byte(conversationID))
	return "h-" + hex.EncodeToString(sum[:16])
}

func refName(conversationID string, number int) string {
	return fmt.Sprintf("%s%s/%06d", RefPrefix, refDir(conversationID), number)
}

// listRefs reads checkpoints under prefix (a conversation's directory, or
// RefPrefix for all), oldest first per conversation.
func (r repo) listRefs(ctx context.Context, prefix string) ([]Checkpoint, error) {
	const format = "%(refname)%00%(objectname)%00%(tree)%00%(parent)%00%(committerdate:unix)%00%(contents)%00%00"
	out, err := r.git().run(ctx, "for-each-ref", "--format="+format, prefix)
	if err != nil {
		return nil, err
	}
	var list []Checkpoint
	for _, record := range strings.Split(out.out, "\x00\x00\n") {
		fields := strings.SplitN(record, "\x00", 6)
		if len(fields) != 6 {
			continue
		}
		ref := fields[0]
		number, err := strconv.Atoi(ref[strings.LastIndex(ref, "/")+1:])
		if err != nil || !strings.HasPrefix(ref, RefPrefix) {
			continue
		}
		unix, _ := strconv.ParseInt(fields[4], 10, 64)
		c := Checkpoint{Ref: ref, Number: number, Commit: fields[1], Tree: fields[2], CreatedAt: time.Unix(unix, 0).UTC()}
		if parents := strings.Fields(fields[3]); len(parents) > 0 {
			c.Head = parents[0]
		}
		c.parseMessage(fields[5])
		list = append(list, c)
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].ConversationID != list[j].ConversationID {
			return list[i].ConversationID < list[j].ConversationID
		}
		return list[i].Number < list[j].Number
	})
	return list, nil
}

// conversationRefs are one conversation's checkpoints, oldest first.
func (r repo) conversationRefs(ctx context.Context, conversationID string) ([]Checkpoint, error) {
	all, err := r.listRefs(ctx, RefPrefix+refDir(conversationID)+"/")
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, c := range all {
		if c.ConversationID == conversationID {
			out = append(out, c)
		}
	}
	return out, nil
}

// deleteRefs removes refs in one transaction, each only if it still points
// where it was read.
func (r repo) deleteRefs(ctx context.Context, list []Checkpoint) error {
	if len(list) == 0 {
		return nil
	}
	var script strings.Builder
	for _, c := range list {
		fmt.Fprintf(&script, "delete %s %s\n", c.Ref, c.Commit)
	}
	_, err := gitCmd{dir: r.top, stdin: []byte(script.String())}.run(ctx, "update-ref", "--stdin")
	return err
}
