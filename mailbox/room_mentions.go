package mailbox

import (
	"regexp"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
)

// Mentions in room posts (docs/architecture/agent-rooms.md §3). The host
// parses them; a model never decides whom its text wakes.

var (
	// A mention is @ and a name, not preceded by a letter, a digit, a dot,
	// a dash or another @, so an email address is no mention.
	mentionPattern = regexp.MustCompile(`(?:^|[^A-Za-z0-9@._-])@([A-Za-z0-9][A-Za-z0-9._-]*)`)
	inlineCode     = regexp.MustCompile("`+[^`]*`+")
	handleUnsafe   = regexp.MustCompile(`[^a-z0-9._-]+`)
)

// everyoneNames wake every agent from a person, and nobody from an agent.
var everyoneNames = map[string]bool{"everyone": true, "all": true}

// mentionNames returns the names a text mentions, lower-cased, in order and
// without repeats. Mentions in fenced code, inline code and quoted lines
// are left out: room history reaches agents as quoted lines, so repeating
// it cannot wake anyone.
func mentionNames(text string) []string {
	var names []string
	seen := map[string]bool{}
	fence := ""
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = trimmed[:3]
			continue
		}
		if strings.HasPrefix(trimmed, ">") {
			continue
		}
		line = inlineCode.ReplaceAllString(line, " ")
		for _, match := range mentionPattern.FindAllStringSubmatch(line, -1) {
			name := strings.ToLower(strings.TrimRight(match[1], ".-_"))
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

// mentionSlug is how a display name is mentioned: lower-cased, with spaces
// turned to dashes.
func mentionSlug(name string) string {
	slug := handleUnsafe.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-")
	return strings.Trim(slug, ".-_")
}

// mentionTarget is what one mentioned name resolved to.
type mentionTarget struct {
	member *core.RoomMember
	// ignored is why the name wakes nobody, when it does not.
	ignored string
}

// resolveMention finds the member a name means: the member whose handle it
// is, or else the one member whose name it is. Two members by that name
// make it ambiguous.
func resolveMention(members []core.RoomMember, name string) mentionTarget {
	for i := range members {
		if strings.EqualFold(members[i].Handle, name) {
			return mentionTarget{member: &members[i]}
		}
	}
	var found *core.RoomMember
	for i := range members {
		if members[i].State == core.RoomMemberLeft || mentionSlug(members[i].Name) != name {
			continue
		}
		if found != nil {
			return mentionTarget{ignored: "matches more than one member; use a handle"}
		}
		found = &members[i]
	}
	if found == nil {
		return mentionTarget{ignored: "is not in this room"}
	}
	return mentionTarget{member: found}
}

// roomWakePlan is whom a post wakes.
type roomWakePlan struct {
	mentions []string
	woke     []core.RoomWake
	ignored  []core.RoomIgnoredMention
}

func (p *roomWakePlan) wake(member, reason string) {
	for _, w := range p.woke {
		if w.Member == member {
			return
		}
	}
	p.woke = append(p.woke, core.RoomWake{Member: member, Reason: reason})
}

func (p *roomWakePlan) ignore(name, reason string) {
	p.ignored = append(p.ignored, core.RoomIgnoredMention{Name: name, Reason: reason})
}

// planRoomWakes decides whom a post wakes (§3). author is the member who
// wrote it. A person's post wakes the agents it mentions, or else follows
// the room's reply mode. An agent's post wakes only the agents it mentions,
// never itself and never by @everyone.
func planRoomWakes(room core.Room, members []core.RoomMember, author core.RoomMember, text string) roomWakePlan {
	var plan roomWakePlan
	byAgent := author.Kind == core.RoomMemberAgent
	everyone, mentionedAgent := false, false
	for _, name := range mentionNames(text) {
		if everyoneNames[name] {
			if byAgent {
				plan.ignore(name, "an agent's @"+name+" wakes nobody")
			} else {
				everyone = true
			}
			continue
		}
		target := resolveMention(members, name)
		if target.member == nil {
			plan.ignore(name, target.ignored)
			continue
		}
		member := *target.member
		plan.mentions = append(plan.mentions, member.ID)
		switch {
		case member.ID == author.ID:
			if byAgent {
				plan.ignore(name, "an agent does not wake itself")
			}
		case member.Kind != core.RoomMemberAgent:
			// People read the room; a mention of one wakes nobody.
		case member.State == core.RoomMemberLeft:
			plan.ignore(name, "has left the room")
		case member.State == core.RoomMemberInvited:
			plan.ignore(name, "has not joined yet")
		case member.State == core.RoomMemberMuted:
			mentionedAgent = true
			plan.ignore(name, "is muted")
		default:
			mentionedAgent = true
			reason := core.RoomWakeMention
			if byAgent {
				reason = core.RoomWakeHandoff
			}
			plan.wake(member.ID, reason)
		}
	}
	if byAgent {
		return plan
	}
	if everyone {
		for _, member := range members {
			if member.Kind == core.RoomMemberAgent && member.State == core.RoomMemberActive {
				plan.wake(member.ID, core.RoomWakeEveryone)
			}
		}
		return plan
	}
	if mentionedAgent {
		return plan
	}
	switch room.ReplyMode {
	case core.RoomReplyAll:
		for _, member := range members {
			if member.Kind == core.RoomMemberAgent && member.State == core.RoomMemberActive {
				plan.wake(member.ID, core.RoomWakeAll)
			}
		}
	case core.RoomReplyMentions:
	default:
		for _, member := range members {
			if member.ID == room.DefaultMember && member.Kind == core.RoomMemberAgent && member.State == core.RoomMemberActive {
				plan.wake(member.ID, core.RoomWakeDefault)
			}
		}
	}
	return plan
}
