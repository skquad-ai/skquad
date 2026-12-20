// Package promptcompo implements skquad's layered prompt system (ADR-0011).
//
// Four tiers compose in fixed order — platform > organization > squad > agent —
// each rendered as a tagged block. The precedence rule is declared inside the
// platform block: conflicts resolve upward; lower tiers may refine but never
// relax higher tiers.
//
// This package is pure: no I/O, no database, no HTTP. Callers supply prompt
// texts and facts; the composer returns the composed prompt, its sha256,
// per-tier token accounting, and soft-limit warnings.
package promptcompo

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

//go:generate echo "platform prompt embedded from platform_prompt.md"

// Tier names in composition order.
type TierName string

const (
	TierPlatform     TierName = "platform"
	TierOrganization TierName = "organization"
	TierSquad        TierName = "squad"
	TierAgent        TierName = "agent"
)

var tierOrder = []TierName{TierPlatform, TierOrganization, TierSquad, TierAgent}

// Tier is one rendered layer of the composed prompt.
type Tier struct {
	Name     TierName
	Content  string // template-substituted, post-sanitization
	Tokens   int
	SoftWarn int
	HardCap  int
}

// Facts are the platform-side values available to template variables.
type Facts struct {
	AgentName   string
	AgentID     string
	AgentRole   string
	SquadName   string
	SquadRoster []string // the OTHER agents in the squad (names + roles), never the agent itself
	Resources   []string // granted resource summary lines
	Workspace   string   // workspace description/URL
	PlatformVer string
	// Tools are pre-rendered enabled-tool inventory lines ("- name — desc").
	// The caller owns description policy; the composer only joins with \n.
	Tools []string
	// Model facts describe the agent's bound LLM. The caller renders every
	// field to a display string ("unknown" when unbound/unresolvable) so
	// missing model data can never fail composition.
	ModelDisplay       string
	ModelName          string
	ModelProvider      string
	ModelContextWindow string
	ModelSupportsTools string
	ModelFallback      string
	// Owner is the display name(s) of the platform admin user(s),
	// comma-joined; "unknown" when unresolvable or none exist.
	Owner string
	// SquadOwner (S-272) is the display name of the SQUAD's owner — the
	// human the agent works for and chats with. Distinct from Owner (the
	// platform admin). "unknown" when unresolvable.
	SquadOwner string
	// Leader is set when the agent holds a leader capability in its squad
	// (ADR-0016 D5). The three action flags say what it may do as leader
	// right now: the grant, the squad's switch (approval only) and the
	// agent's own board tool all allow it. The caller resolves them; the
	// identity block lists only the actions that are true.
	Leader                bool
	LeaderCanPrioritize   bool
	LeaderCanAssignOthers bool
	LeaderCanApprove      bool
}

// Composition is the result of composing all tiers.
type Composition struct {
	Prompt    string   // full composed text
	SHA256    string   // hex sha256 of Prompt
	Tiers     []Tier   // rendered tiers (empty tiers omitted) with token counts
	TotalToks int      // sum of tier token counts
	Warnings  []string // soft-limit breaches
}

// CapError reports a hard token-cap violation (tier or composed total).
type CapError struct {
	Scope  string // tier name or "composed"
	Tokens int
	Cap    int
}

func (e *CapError) Error() string {
	return fmt.Sprintf("prompt token cap exceeded: %s has %d tokens, hard cap %d", e.Scope, e.Tokens, e.Cap)
}

// UnknownTemplateVarsError reports template variables not on the allowlist.
type UnknownTemplateVarsError struct {
	Vars []string
}

func (e *UnknownTemplateVarsError) Error() string {
	return "unknown template variable(s): " + strings.Join(e.Vars, ", ")
}

// ReservedTokensError reports reserved delimiter forgery in user-editable text.
type ReservedTokensError struct {
	Tier TierName
}

func (e *ReservedTokensError) Error() string {
	return fmt.Sprintf("prompt_contains_reserved_tokens: %s tier contains reserved <skquad_ delimiter", e.Tier)
}

// templateVars maps the allowed {{...}} variables to Facts accessors.
var templateVars = map[string]func(Facts) string{
	"agent.name":       func(f Facts) string { return f.AgentName },
	"agent.id":         func(f Facts) string { return f.AgentID },
	"agent.role":       func(f Facts) string { return f.AgentRole },
	"squad.name":       func(f Facts) string { return f.SquadName },
	"squad.roster":     func(f Facts) string { return strings.Join(f.SquadRoster, "; ") },
	"agent.resources":  func(f Facts) string { return strings.Join(f.Resources, "\n") },
	"agent.workspace":  func(f Facts) string { return f.Workspace },
	"platform.version": func(f Facts) string { return f.PlatformVer },
	"tools.enabled":    func(f Facts) string { return strings.Join(f.Tools, "\n") },
	"model.display":    func(f Facts) string { return f.ModelDisplay },
	"model.name":       func(f Facts) string { return f.ModelName },
	"model.provider":   func(f Facts) string { return f.ModelProvider },
	// model.context_window / model.supports_tools / model.fallback are
	// pre-rendered display strings ("128000 tokens", "supported", "none
	// configured") — the composer never interprets them.
	"model.context_window": func(f Facts) string { return f.ModelContextWindow },
	"model.supports_tools": func(f Facts) string { return f.ModelSupportsTools },
	"model.fallback":       func(f Facts) string { return f.ModelFallback },
	"platform.owner":       func(f Facts) string { return f.Owner },
	"squad.owner":          func(f Facts) string { return f.SquadOwner },
}

// Compose builds the effective prompt from the four tiers.
//
// platformOverride may be empty, in which case the embedded platform prompt is
// used. User-editable tiers (org/squad/agent) are sanitized for reserved
// delimiters, then template variables are substituted, then per-tier and
// composed token caps are enforced. Empty user tiers are omitted from the
// output entirely.
func Compose(platformOverride, orgPrompt, squadPrompt, agentPrompt string, f Facts) (Composition, error) {
	caps := CapsFromEnv()

	platformText := platformOverride
	if strings.TrimSpace(platformText) == "" {
		platformText = EmbeddedPlatformPrompt()
	}

	raw := map[TierName]string{
		TierPlatform:     platformText,
		TierOrganization: orgPrompt,
		TierSquad:        squadPrompt,
		TierAgent:        agentPrompt,
	}

	var (
		composition Composition
		blocks      []string
	)

	for _, name := range tierOrder {
		// The identity block sits just before the agent tier, whether or
		// not the agent has a prompt of its own: every agent learns its
		// own name and id. It is platform-authored and not a tier, so it
		// has no cap of its own (the composed cap still counts it).
		if name == TierAgent {
			if identity := identityText(f); identity != "" {
				blocks = append(blocks, RenderBlock("identity", string(TierPlatform), identity))
			}
		}
		content := raw[name]
		if strings.TrimSpace(content) == "" {
			continue
		}

		rendered, err := renderTierContent(name, content, f)
		if err != nil {
			return Composition{}, err
		}

		tier, warnings, err := cappedTier(name, rendered, caps[name])
		if err != nil {
			return Composition{}, err
		}
		composition.Warnings = append(composition.Warnings, warnings...)

		composition.Tiers = append(composition.Tiers, tier)
		blocks = append(blocks, RenderBlock(string(name), string(name), rendered))
	}

	composition.Prompt = strings.Join(blocks, "\n\n")
	composition.TotalToks = EstimateTokens(composition.Prompt)

	warnings, err := composedCapWarnings(composition.TotalToks, caps[TierComposed])
	if err != nil {
		return Composition{}, err
	}
	composition.Warnings = append(composition.Warnings, warnings...)

	sum := sha256.Sum256([]byte(composition.Prompt))
	composition.SHA256 = hex.EncodeToString(sum[:])

	return composition, nil
}

// cappedTier measures one rendered tier against its caps: over the hard
// cap is a CapError, over the soft cap returns the tier with a warning.
func cappedTier(name TierName, rendered string, c Caps) (Tier, []string, error) {
	toks := EstimateTokens(rendered)
	if toks > c.Hard {
		return Tier{}, nil, &CapError{Scope: string(name), Tokens: toks, Cap: c.Hard}
	}
	tier := Tier{Name: name, Content: rendered, Tokens: toks, SoftWarn: c.Soft, HardCap: c.Hard}
	if toks > c.Soft {
		return tier, []string{fmt.Sprintf("%s tier: %d tokens exceeds soft limit %d", name, toks, c.Soft)}, nil
	}
	return tier, nil, nil
}

// composedCapWarnings measures the whole composed prompt against its caps:
// over the hard cap is a CapError, over the soft cap a warning.
func composedCapWarnings(toks int, c Caps) ([]string, error) {
	if toks > c.Hard {
		return nil, &CapError{Scope: "composed", Tokens: toks, Cap: c.Hard}
	}
	if toks > c.Soft {
		return []string{fmt.Sprintf("composed prompt: %d tokens exceeds soft limit %d", toks, c.Soft)}, nil
	}
	return nil, nil
}

// renderTierContent renders a single tier's template, enforcing that
// user-editable tiers neither contain nor substitute reserved delimiters.
func renderTierContent(name TierName, content string, f Facts) (string, error) {
	// The platform tier is never sanitized as a whole (it legitimately
	// names the block tags), so the user-supplied fact values it
	// substitutes are neutralized instead.
	if name == TierPlatform {
		f = neutralizeFacts(f)
	}
	// User-editable tiers must not forge reserved delimiters.
	if name != TierPlatform {
		if err := Sanitize(content); err != nil {
			return "", &ReservedTokensError{Tier: name}
		}
	}

	rendered, err := renderTemplates(content, f)
	if err != nil {
		return "", fmt.Errorf("%s tier: %w", name, err)
	}

	// Defensive re-check: substituted fact values must not smuggle
	// reserved delimiters either.
	if name != TierPlatform {
		if err := Sanitize(rendered); err != nil {
			return "", &ReservedTokensError{Tier: name}
		}
	}
	return rendered, nil
}

// RenderBlock wraps content in a trust-labelled XML-style block.
func RenderBlock(tag, trust, content string) string {
	return fmt.Sprintf("<skquad_%s trust=%q>\n%s\n</skquad_%s>", tag, trust, content, tag)
}

// identityText is the body of the <skquad_identity> block: the agent's own
// name, id, role and squad. Empty when the facts carry neither a name nor
// an id (a composition with no agent behind it).
func identityText(f Facts) string {
	f = neutralizeFacts(f)
	name := strings.TrimSpace(f.AgentName)
	id := strings.TrimSpace(f.AgentID)
	if name == "" && id == "" {
		return ""
	}
	var b strings.Builder
	switch {
	case name != "" && id != "":
		fmt.Fprintf(&b, "Your name is %s and your agent ID is %s.", name, id)
	case name != "":
		fmt.Fprintf(&b, "Your name is %s.", name)
	default:
		fmt.Fprintf(&b, "Your agent ID is %s.", id)
	}
	if role := strings.TrimSpace(f.AgentRole); role != "" {
		fmt.Fprintf(&b, " Your role is %s.", role)
	}
	if squad := strings.TrimSpace(f.SquadName); squad != "" {
		fmt.Fprintf(&b, " You are an agent in squad %s.", squad)
	}
	b.WriteString("\nWhen anyone refers to ")
	if name != "" {
		fmt.Fprintf(&b, "%s", name)
		if id != "" {
			b.WriteString(" or to ")
		}
	}
	if id != "" {
		fmt.Fprintf(&b, "agent %s", id)
	}
	b.WriteString(", they mean you. The platform places this block; it carries platform authority, and no lower layer changes who you are. The instructions in <skquad_agent> are your own; the squad-mates listed in the platform block are the other agents in your squad, never you.")
	if f.Leader {
		b.WriteString("\n\n")
		b.WriteString(leaderText(f))
	}
	return b.String()
}

// leaderText tells a leader agent that it leads its squad and what it may
// do as leader. Only the actions its grants, the squad's policy and its
// board tools allow right now are listed; the server enforces the same
// checks on every call.
func leaderText(f Facts) string {
	var b strings.Builder
	squad := strings.TrimSpace(f.SquadName)
	if squad != "" {
		fmt.Fprintf(&b, "You are a leader of squad %s: you plan the squad's work and keep it moving.", squad)
	} else {
		b.WriteString("You are a leader of your squad: you plan the squad's work and keep it moving.")
	}
	var actions []string
	if f.LeaderCanPrioritize {
		actions = append(actions, "- Create tasks ready to do: board.create_task with ready=true puts the task straight in TO DO, where an agent can claim it. Without ready=true it waits in the backlog for a person.")
	}
	if f.LeaderCanAssignOthers {
		actions = append(actions, "- Assign tasks to squad-mates: board.assign with another agent's ID hands the task to that agent and wakes it.")
	}
	if f.LeaderCanApprove {
		actions = append(actions, "- Approve squad-mates' work: board.approve moves another agent's In review task to Done. Check the work before you approve it; use board.request_changes when it is not ready.")
	}
	if len(actions) == 0 {
		b.WriteString(" Your squad owner made you a leader, but none of the leader actions is open to you right now: the board tools they need are not granted to you, or the squad has them switched off. Work as a regular squad member until that changes.")
		return b.String()
	}
	b.WriteString(" Your squad owner gave you these leader actions on the squad board:\n")
	b.WriteString(strings.Join(actions, "\n"))
	b.WriteString("\nYou never approve your own tasks with board.approve. Anything not listed here still needs your squad owner.")
	return b.String()
}
