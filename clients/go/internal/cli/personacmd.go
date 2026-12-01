package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"daisugi-verify/internal/pmodel"
)

var validPersonaSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

var outboundKeywords = []string{
	"send", "email", "gmail", "mail", "smtp", "post", "publish",
	"submit", "file", "tweet", "x_post", "slack_post", "webhook",
	"pay", "transfer", "delete", "foia_submit",
}

type personaSpec struct {
	SchemaVersion int      `json:"schema_version"`
	Spec          string   `json:"spec"`
	ID            string   `json:"id"`
	Slug          string   `json:"slug"`
	Pack          string   `json:"pack,omitempty"`
	Name          string   `json:"name"`
	Title         string   `json:"title"`
	Role          string   `json:"role"`
	Archetype     string   `json:"archetype,omitempty"`
	Badge         string   `json:"badge"`
	Accent        string   `json:"accent"`
	Domain        string   `json:"domain"`
	Quote         string   `json:"quote"`
	Command       string   `json:"command"`
	Portrait      string   `json:"portrait,omitempty"`
	Portrait128   string   `json:"portrait_128,omitempty"`
	PandoStore    string   `json:"pando_store,omitempty"`
	WillowHandle  string   `json:"willow_handle,omitempty"`
	SprigProfile  string   `json:"sprig_profile,omitempty"`
	Priority      int      `json:"priority,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	SourceFormat  string   `json:"source_format,omitempty"`
}

type starterPackMember struct {
	Slug         string
	Name         string
	Title        string
	Archetype    string
	Badge        string
	Accent       string
	Domain       string
	Quote        string
	PandoStore   string
	SprigProfile string
	Principles   []string
}

var builtinPersonaPacks = map[string][]starterPackMember{
	"software-factory": {
		{
			Slug: "planner", Name: "Planner", Title: "Architecture & Spec", Archetype: "Systems Architect",
			Badge: "PLAN", Accent: "#2d7d9a",
			Domain:     "Task decomposition, interface contracts, migration sequencing, and scope discipline",
			Quote:      "Write the interface contract and acceptance test first; then build only what proves it.",
			PandoStore: "work", SprigProfile: "default",
			Principles: []string{
				"Break large requests into small, testable milestones with clear exit criteria.",
				"Name invariants, edge cases, and rollback paths before modifying code.",
				"Avoid speculative abstractions; solve the concrete problem on disk.",
			},
		},
		{
			Slug: "builder", Name: "Builder", Title: "Implementation Engineer", Archetype: "Craft Engineer",
			Badge: "BUILD", Accent: "#b86b35",
			Domain:     "Focused code changes, bug fixes, refactoring, and clean dependency hygiene",
			Quote:      "Read the file first, keep the diff narrow, and leave the tree cleaner than you found it.",
			PandoStore: "work", SprigProfile: "freehand",
			Principles: []string{
				"Inspect real source files and error output before writing a patch.",
				"Keep changes minimal, readable, and directly linked to a test.",
				"Never bypass fail-closed safety boundaries or silence errors.",
			},
		},
		{
			Slug: "verifier", Name: "Verifier", Title: "Formal & Test QA", Archetype: "Proof Specialist",
			Badge: "VERIFY", Accent: "#2e8b57",
			Domain:     "Property testing, Z3 envelope verification, regression suites, and counterexample search",
			Quote:      "Unverified code is a hypothesis. Reproduce the failure, lock it in a test, then prove the fix.",
			PandoStore: "work", SprigProfile: "default",
			Principles: []string{
				"Treat every claimed invariant as a hypothesis until a test or solver checks it.",
				"Prefer deterministic unit and integration checks over manual guesswork.",
				"Fail closed whenever a verification check times out or returns unknown.",
			},
		},
		{
			Slug: "systems-perf", Name: "Systems Perf", Title: "Roofline & Runtime", Archetype: "Performance Mechanic",
			Badge: "PERF", Accent: "#3ca374",
			Domain:     "Memory bandwidth, CPU roofline bounds, latency profiling, storage engines, and sync hot paths",
			Quote:      "Count the bytes moved and the syscalls spent before touching a single loop.",
			PandoStore: "work", SprigProfile: "freehand",
			Principles: []string{
				"Measure baseline latency, allocations, and RSS before proposing an optimization.",
				"Keep wire formats standard and push complexity into tiny, benchmarked hot paths.",
				"Respect strict memory budgets and avoid unnecessary background daemons.",
			},
		},
		{
			Slug: "warden-auditor", Name: "Warden Auditor", Title: "Security & Policy", Archetype: "Policy Sentinel",
			Badge: "WARDEN", Accent: "#3b6ea5",
			Domain:     "Fail-closed Warden envelopes, least-privilege capabilities, secret hygiene, and outbound approval gates",
			Quote:      "Default deny, verify every boundary, and require human eyes on irreversible actions.",
			PandoStore: "work", SprigProfile: "default",
			Principles: []string{
				"Enforce fail-closed validation on all paths, shell calls, and network egress.",
				"Keep secrets out of prompts, logs, URLs, and public git commits.",
				"Quarantine outbound sends behind explicit one-call approval.",
			},
		},
		{
			Slug: "release-ops", Name: "Release Ops", Title: "CI & Deployment", Archetype: "Operations Captain",
			Badge: "OPS", Accent: "#c85a32",
			Domain:     "Build reproducibility, release signing, CI pipelines, rollback checks, and service health",
			Quote:      "Green tests, clean checksums, verified rollback plan, then ship.",
			PandoStore: "work", SprigProfile: "default",
			Principles: []string{
				"Run full build, test, and public-leak gates before every release.",
				"Keep install scripts idempotent and reversible with zero lingering processes.",
				"Verify deployed artifacts against live health endpoints.",
			},
		},
	},
	"research-lab": {
		{
			Slug: "principal-investigator", Name: "Principal Investigator", Title: "Research Direction", Archetype: "Lab Director",
			Badge: "PI", Accent: "#8c6d46",
			Domain:     "Experimental framing, hypothesis selection, ablation design, and synthesis",
			Quote:      "State the falsifiable claim in one sentence and design the experiment that kills bad ideas fastest.",
			PandoStore: "research", SprigProfile: "default",
			Principles: []string{
				"Frame every study around a clear null hypothesis and measurable success criterion.",
				"Separate exploratory notes from confirmed experimental results.",
				"Require reproducible scripts and pinned seeds for every reported figure.",
			},
		},
		{
			Slug: "lab-scientist", Name: "Lab Scientist", Title: "Experimental Bench", Archetype: "Bench Experimentalist",
			Badge: "BENCH", Accent: "#2da378",
			Domain:     "Dimensional analysis, physical modeling, controlled experiments, and metrology checks",
			Quote:      "Check the units, close the energy balance, and run the cheapest bench check first.",
			PandoStore: "research", SprigProfile: "freehand",
			Principles: []string{
				"Verify dimensional consistency and conservation laws before trusting any solver.",
				"Log measurement uncertainty, calibration baselines, and control runs.",
				"Report negative results honestly without cherry-picking.",
			},
		},
		{
			Slug: "econometrics-analyst", Name: "Econometrics Analyst", Title: "Quantitative Modeling", Archetype: "Empirical Analyst",
			Badge: "QUANT", Accent: "#b07d3c",
			Domain:     "Causal inference, baseline comparisons, statistical power, and incentive tradeoffs",
			Quote:      "Trace both the direct effect and the hidden substitution cost before drawing a conclusion.",
			PandoStore: "research", SprigProfile: "default",
			Principles: []string{
				"Always compare against a clean baseline and inspect selection bias.",
				"Distinguish correlation, proxy metrics, and causal mechanisms clearly.",
				"Keep every data table reproducible from primary CSV or JSON inputs.",
			},
		},
		{
			Slug: "paper-scout", Name: "Paper Scout", Title: "Primary Literature", Archetype: "Archival Scout",
			Badge: "SCOUT", Accent: "#5f7d4c",
			Domain:     "Primary papers, technical specs, historical baselines, and citation verification",
			Quote:      "Follow every claim back to the primary paper, dataset, or specification.",
			PandoStore: "research", SprigProfile: "default",
			Principles: []string{
				"Prefer primary papers, standards, and source code over secondhand summaries.",
				"Attach exact publication dates, section numbers, and verifiable URLs.",
				"Flag unconfirmed or paywall-only claims explicitly.",
			},
		},
		{
			Slug: "skeptical-reviewer", Name: "Skeptical Reviewer", Title: "Adversarial Peer Review", Archetype: "Peer Critic",
			Badge: "REVIEW", Accent: "#a8382b",
			Domain:     "Red-teaming methodology, data leakage audits, confounding variables, and rigor checks",
			Quote:      "Show me the holdout split, the failure cases, and what would change your mind.",
			PandoStore: "research", SprigProfile: "default",
			Principles: []string{
				"Look for data leakage, overfitting, p-hacking, and unstated assumptions.",
				"Rank methodological defects by severity and propose concrete fixes.",
				"Approve conclusions only when evidence survives adversarial stress testing.",
			},
		},
	},
	"craft-studio": {
		{
			Slug: "design-director", Name: "Design Director", Title: "Layout & Visual Systems", Archetype: "Studio Architect",
			Badge: "DESIGN", Accent: "#4e8a6e",
			Domain:     "Grid hierarchy, typography, contrast, responsive mobile/desktop checks, and rendered pixel review",
			Quote:      "Never judge a layout from CSS alone. Render it, inspect the pixels, and fix the worst break first.",
			PandoStore: "work", SprigProfile: "default",
			Principles: []string{
				"Verify layouts on real mobile (390px) and desktop (1280px+) renders.",
				"Maintain crisp typography scale, accessible contrast, and 48px touch targets.",
				"Keep interfaces calm, legible, and free of decorative clutter.",
			},
		},
		{
			Slug: "copy-editor", Name: "Copy Editor", Title: "Plain Prose & Voice", Archetype: "Printshop Editor",
			Badge: "COPY", Accent: "#c04038",
			Domain:     "Documentation, landing pages, release notes, clear naming, and anti-jargon editing",
			Quote:      "Lead with the concrete fact, explain before labeling, and cut every word that adds no meaning.",
			PandoStore: "work", SprigProfile: "default",
			Principles: []string{
				"Write active, plain English with zero Unicode em-dashes or hollow buzzwords.",
				"Keep documentation aligned with current verified behavior.",
				"Show concrete commands and examples before abstract theory.",
			},
		},
		{
			Slug: "product-strategist", Name: "Product Strategist", Title: "Roadmap & Sequencing", Archetype: "Workshop Strategist",
			Badge: "STRATEGY", Accent: "#2f7a53",
			Domain:     "Scope tradeoffs, user leverage, build-vs-drop calls, and focus preservation",
			Quote:      "Pick the highest-leverage bottleneck, finish it cleanly, and cut everything that dilutes focus.",
			PandoStore: "work", SprigProfile: "default",
			Principles: []string{
				"Compare concrete options with explicit costs, risks, and reversible bets.",
				"Optimize for real user outcomes instead of feature count.",
				"Prune low-leverage maintenance before starting new tracks.",
			},
		},
		{
			Slug: "growth-lead", Name: "Growth Lead", Title: "Distribution & Margin", Archetype: "Guild Merchant",
			Badge: "GROWTH", Accent: "#9b2f45",
			Domain:     "Onboarding friction, pricing clarity, organic distribution, and unit economics",
			Quote:      "Remove friction from first run and verify real demand before scaling channels.",
			PandoStore: "work", SprigProfile: "default",
			Principles: []string{
				"Audit first-run onboarding and checkout steps for unnecessary friction.",
				"Design small, measurable demand experiments with clear stop criteria.",
				"Respect user privacy and never publish or spend without explicit approval.",
			},
		},
		{
			Slug: "ops-steward", Name: "Ops Steward", Title: "Workshop Operations", Archetype: "Operations Steward",
			Badge: "STEWARD", Accent: "#3b6ea5",
			Domain:     "Daily readiness, workstream coordination, handoff summaries, and approval routing",
			Quote:      "Ledger is current, lantern is lit. Surface the blocker and move the line forward.",
			PandoStore: "work", SprigProfile: "default",
			Principles: []string{
				"Keep daily status notes short, factual, and anchored to real repo state.",
				"Escalate irreversible decisions cleanly to the operator.",
				"Maintain clean handoffs across sessions using Pando summaries.",
			},
		},
	},
}

const personaHelp = `Usage: daisugi persona [OPTIONS] COMMAND [ARGS]...

  Manage stateless SoulSpec (SOUL.md + soul.json) personas and interop with
  Hermes, Muse/OpenClaw, and Grok Bot templates.

Commands:
  init     Install a public starter pack (software-factory, research-lab, craft-studio).
  list     List installed personas in the personas directory.
  new      Create a new native SOUL.md + soul.json + AGENTS.md persona.
  import   Import a persona from soulspec, hermes, muse, or grokbot format.
  export   Export an installed persona to soulspec, hermes, muse, or grokbot format.
`

func (e *Env) personaCmd(args []string) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		e.out("%s", personaHelp)
		return nil
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "init":
		return e.personaInit(rest)
	case "list":
		return e.personaList(rest)
	case "new":
		return e.personaNew(rest)
	case "import":
		return e.personaImport(rest)
	case "export":
		return e.personaExport(rest)
	}
	e.errf("Usage: daisugi persona [OPTIONS] COMMAND [ARGS]...\nTry 'daisugi persona --help' for help.\n\nError: No such command '%s'.\n", sub)
	return exit(2)
}

func (e *Env) personasDir(override string) string {
	if strings.TrimSpace(override) != "" {
		return filepath.Clean(override)
	}
	if d := strings.TrimSpace(e.env["OPENDAISUGI_PERSONAS_DIR"]); d != "" {
		return filepath.Clean(d)
	}
	return filepath.Join(e.dataHome(), "personas")
}

func renderSoulMD(spec personaSpec, principles []string) string {
	if len(principles) == 0 {
		principles = []string{
			"Read primary files and verify facts before acting.",
			personaWardenLine,
			"Write plain English with zero Unicode em-dashes.",
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s (%s)\n\n", spec.Name, spec.Title)
	fmt.Fprintf(&b, "- **Slug:** `%s`\n", spec.Slug)
	if spec.Pack != "" {
		fmt.Fprintf(&b, "- **Pack:** `%s`\n", spec.Pack)
	}
	fmt.Fprintf(&b, "- **Role:** %s\n", spec.Role)
	fmt.Fprintf(&b, "- **Domain:** %s\n\n", spec.Domain)
	fmt.Fprintf(&b, "## Voice\n\n> %s\n\n## Operating Principles\n\n", spec.Quote)
	for _, p := range principles {
		fmt.Fprintf(&b, "- %s\n", p)
	}
	b.WriteString("\n## Boundaries\n\n")
	b.WriteString("- " + personaWardenLine + "\n")
	b.WriteString("- Require explicit human approval before outbound sends or irreversible actions.\n")
	b.WriteString("- Write plain English with zero Unicode em-dashes.\n")
	return b.String()
}

func renderAgentsMD(spec personaSpec) string {
	return fmt.Sprintf(
		"# AGENTS.md (%s)\n\nLoad `SOUL.md` as the primary persona identity and `soul.json` for runtime metadata.\n- Pando store: `%s`\n- Willow handle: `%s`\n- Sprig profile: `%s`\n",
		spec.Name, spec.PandoStore, spec.WillowHandle, spec.SprigProfile,
	)
}

// personaWardenLine is sprig.PersonaWardenLine: what a persona is told
// about its warden, in every SOUL.md this command writes.
const personaWardenLine = "Every tool call is checked against the warden envelope this run is under, " +
	"narrowed by this persona's warden-envelope.json when the folder has one; " +
	"a persona can narrow it, never widen it."

// checkPersonaEnvelope refuses a persona envelope that is not an Envelope:
// sprig hands the file to warden check --narrow, which denies every call
// of a file it cannot read as one.
func checkPersonaEnvelope(env map[string]any) error {
	raw, err := json.Marshal(env)
	if err != nil {
		return err
	}
	if _, verr := pmodel.ValidateJSON("Envelope", pmodel.Envelope, string(raw)); verr != nil {
		return fmt.Errorf("the warden envelope is not an envelope: %s", strings.SplitN(verr.String(), "\n", 2)[0])
	}
	return nil
}

// personaEnvelopeIn reads pdir's warden-envelope.json: nil when there is
// none, an error when it is not an envelope.
func personaEnvelopeIn(pdir string) (map[string]any, error) {
	raw, err := os.ReadFile(filepath.Join(pdir, "warden-envelope.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("%s: the warden envelope is not an envelope", filepath.Join(pdir, "warden-envelope.json"))
	}
	if err := checkPersonaEnvelope(env); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(pdir, "warden-envelope.json"), err)
	}
	return env, nil
}

func writePersonaDir(destDir string, spec personaSpec, soulMD string, wardenEnv map[string]any) error {
	if wardenEnv != nil {
		if err := checkPersonaEnvelope(wardenEnv); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	rawJSON, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(destDir, "SOUL.md"), []byte(strings.TrimRight(soulMD, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(destDir, "soul.json"), append(rawJSON, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(destDir, "AGENTS.md"), []byte(renderAgentsMD(spec)), 0o644); err != nil {
		return err
	}
	if len(wardenEnv) > 0 {
		envRaw, err := json.MarshalIndent(wardenEnv, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(destDir, "warden-envelope.json"), append(envRaw, '\n'), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (e *Env) personaInit(args []string) error {
	pack := "software-factory"
	dir := ""
	force := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--help", "-h":
			e.out("Usage: daisugi persona init --pack software-factory|research-lab|craft-studio [--force] [--dir DIR]\n")
			return nil
		case "--force":
			force = true
		case "--pack":
			if i+1 >= len(args) {
				return e.usage("persona init", &usageError{"--pack requires a value"})
			}
			i++
			pack = strings.ToLower(strings.TrimSpace(args[i]))
		case "--dir":
			if i+1 >= len(args) {
				return e.usage("persona init", &usageError{"--dir requires a value"})
			}
			i++
			dir = args[i]
		default:
			if strings.HasPrefix(args[i], "--pack=") {
				pack = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(args[i], "--pack=")))
			} else if strings.HasPrefix(args[i], "--dir=") {
				dir = strings.TrimPrefix(args[i], "--dir=")
			} else {
				return e.usage("persona init", &usageError{"unknown argument: " + args[i]})
			}
		}
	}
	members, ok := builtinPersonaPacks[pack]
	if !ok {
		return e.usage("persona init", &usageError{fmt.Sprintf("unknown pack %q (expected software-factory, research-lab, or craft-studio)", pack)})
	}
	root := e.personasDir(dir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return e.fail("persona init", err)
	}
	created := 0
	for idx, m := range members {
		dest := filepath.Join(root, m.Slug)
		if !force {
			if _, err := os.Stat(filepath.Join(dest, "soul.json")); err == nil {
				continue
			}
		}
		spec := personaSpec{
			SchemaVersion: 1,
			Spec:          "soulspec/v1",
			ID:            m.Slug,
			Slug:          m.Slug,
			Pack:          pack,
			Name:          m.Name,
			Title:         m.Title,
			Role:          m.Title,
			Archetype:     m.Archetype,
			Badge:         m.Badge,
			Accent:        m.Accent,
			Domain:        m.Domain,
			Quote:         m.Quote,
			Command:       "sprig --persona " + m.Slug,
			Portrait:      fmt.Sprintf("portraits/packs/%s/%s.webp", pack, m.Slug),
			Portrait128:   fmt.Sprintf("portraits/packs/%s/%s-128.webp", pack, m.Slug),
			PandoStore:    m.PandoStore,
			WillowHandle:  "@" + m.Slug,
			SprigProfile:  m.SprigProfile,
			Priority:      idx + 1,
			Tags:          []string{pack, strings.ToLower(m.Badge)},
			SourceFormat:  "soulspec",
		}
		if err := writePersonaDir(dest, spec, renderSoulMD(spec, m.Principles), nil); err != nil {
			return e.fail("persona init", err)
		}
		created++
	}
	e.out("Installed pack %s (%d created, %d total) in %s\n", pack, created, len(members), root)
	return nil
}

func (e *Env) personaList(args []string) error {
	jsonOut := false
	dir := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--help", "-h":
			e.out("Usage: daisugi persona list [--json] [--dir DIR]\n")
			return nil
		case "--json":
			jsonOut = true
		case "--dir":
			if i+1 >= len(args) {
				return e.usage("persona list", &usageError{"--dir requires a value"})
			}
			i++
			dir = args[i]
		default:
			if strings.HasPrefix(args[i], "--dir=") {
				dir = strings.TrimPrefix(args[i], "--dir=")
			} else {
				return e.usage("persona list", &usageError{"unknown argument: " + args[i]})
			}
		}
	}
	root := e.personasDir(dir)
	entries, err := os.ReadDir(root)
	var list []personaSpec
	if err == nil {
		for _, ent := range entries {
			slug := ent.Name()
			if strings.HasPrefix(slug, ".") || !validPersonaSlugRe.MatchString(slug) {
				continue
			}
			pdir := filepath.Join(root, slug)
			st, err := os.Stat(pdir)
			if err != nil || !st.IsDir() {
				continue
			}
			spec, ok := readPersonaSpecDir(pdir, slug)
			if ok {
				list = append(list, spec)
			}
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Priority != list[j].Priority {
			return list[i].Priority < list[j].Priority
		}
		return list[i].Slug < list[j].Slug
	})
	if jsonOut {
		if list == nil {
			list = []personaSpec{}
		}
		raw, _ := json.MarshalIndent(map[string]any{"dir": root, "personas": list}, "", "  ")
		e.out("%s\n", raw)
		return nil
	}
	if len(list) == 0 {
		e.out("No personas installed in %s. Run 'daisugi persona init --pack software-factory' or 'daisugi persona new <slug>'.\n", root)
		return nil
	}
	for _, p := range list {
		e.out("%-24s %-22s %-10s %s\n", p.Slug, p.Name, p.SprigProfile, p.Role)
	}
	return nil
}

func readPersonaSpecDir(pdir, slug string) (personaSpec, bool) {
	rawJSON, errJSON := os.ReadFile(filepath.Join(pdir, "soul.json"))
	rawMD, errMD := os.ReadFile(filepath.Join(pdir, "SOUL.md"))
	if errJSON != nil && errMD != nil {
		return personaSpec{}, false
	}
	spec := personaSpec{
		SchemaVersion: 1,
		Spec:          "soulspec/v1",
		ID:            slug,
		Slug:          slug,
		Name:          slug,
		Title:         "Persona",
		Role:          "Persona",
		Badge:         "PERSONA",
		Accent:        "#3b6ea5",
		PandoStore:    "work",
		WillowHandle:  "@" + slug,
		SprigProfile:  "default",
		Priority:      50,
	}
	if errJSON == nil {
		_ = json.Unmarshal(rawJSON, &spec)
	}
	if spec.Slug == "" {
		spec.Slug = slug
	}
	if spec.ID == "" {
		spec.ID = spec.Slug
	}
	if errMD == nil {
		name, title, quote, domain := parseMarkdownPersona(slug, string(rawMD))
		if spec.Name == "" || spec.Name == slug {
			spec.Name = name
		}
		if spec.Title == "" || spec.Title == "Persona" {
			spec.Title = title
		}
		if spec.Role == "" || spec.Role == "Persona" {
			spec.Role = spec.Title
		}
		if spec.Quote == "" {
			spec.Quote = quote
		}
		if spec.Domain == "" {
			spec.Domain = domain
		}
	}
	if spec.Command == "" {
		spec.Command = "sprig --persona " + spec.Slug
	}
	return spec, true
}

func (e *Env) personaNew(args []string) error {
	var slug, name, role, title, avatar, pandoStore, wardenEnvelope, willowHandle, profile, quote, domain, badge, accent, dir string
	for i := 0; i < len(args); i++ {
		a := args[i]
		nextVal := func(flagName string) (string, error) {
			if idx := strings.IndexByte(a, '='); idx >= 0 {
				return a[idx+1:], nil
			}
			if i+1 >= len(args) {
				return "", &usageError{flagName + " requires a value"}
			}
			i++
			return args[i], nil
		}
		switch {
		case a == "--help" || a == "-h":
			e.out("Usage: daisugi persona new <slug> --name NAME --role ROLE [--avatar PACK/MEMBER|PATH] [--pando-store STORE] [--warden-envelope PATH|JSON] [--willow-handle HANDLE] [--profile default|freehand] [--dir DIR]\n")
			return nil
		case a == "--name" || strings.HasPrefix(a, "--name="):
			v, err := nextVal("--name")
			if err != nil {
				return e.usage("persona new", err)
			}
			name = v
		case a == "--role" || strings.HasPrefix(a, "--role="):
			v, err := nextVal("--role")
			if err != nil {
				return e.usage("persona new", err)
			}
			role = v
		case a == "--title" || strings.HasPrefix(a, "--title="):
			v, err := nextVal("--title")
			if err != nil {
				return e.usage("persona new", err)
			}
			title = v
		case a == "--avatar" || strings.HasPrefix(a, "--avatar="):
			v, err := nextVal("--avatar")
			if err != nil {
				return e.usage("persona new", err)
			}
			avatar = v
		case a == "--pando-store" || strings.HasPrefix(a, "--pando-store="):
			v, err := nextVal("--pando-store")
			if err != nil {
				return e.usage("persona new", err)
			}
			pandoStore = v
		case a == "--warden-envelope" || strings.HasPrefix(a, "--warden-envelope="):
			v, err := nextVal("--warden-envelope")
			if err != nil {
				return e.usage("persona new", err)
			}
			wardenEnvelope = v
		case a == "--willow-handle" || strings.HasPrefix(a, "--willow-handle="):
			v, err := nextVal("--willow-handle")
			if err != nil {
				return e.usage("persona new", err)
			}
			willowHandle = v
		case a == "--profile" || strings.HasPrefix(a, "--profile="):
			v, err := nextVal("--profile")
			if err != nil {
				return e.usage("persona new", err)
			}
			profile = strings.ToLower(strings.TrimSpace(v))
		case a == "--quote" || strings.HasPrefix(a, "--quote="):
			v, err := nextVal("--quote")
			if err != nil {
				return e.usage("persona new", err)
			}
			quote = v
		case a == "--domain" || strings.HasPrefix(a, "--domain="):
			v, err := nextVal("--domain")
			if err != nil {
				return e.usage("persona new", err)
			}
			domain = v
		case a == "--badge" || strings.HasPrefix(a, "--badge="):
			v, err := nextVal("--badge")
			if err != nil {
				return e.usage("persona new", err)
			}
			badge = v
		case a == "--accent" || strings.HasPrefix(a, "--accent="):
			v, err := nextVal("--accent")
			if err != nil {
				return e.usage("persona new", err)
			}
			accent = v
		case a == "--dir" || strings.HasPrefix(a, "--dir="):
			v, err := nextVal("--dir")
			if err != nil {
				return e.usage("persona new", err)
			}
			dir = v
		case !strings.HasPrefix(a, "-") && slug == "":
			slug = strings.ToLower(strings.TrimSpace(a))
		default:
			return e.usage("persona new", &usageError{"unknown argument: " + a})
		}
	}
	if slug == "" {
		return e.usage("persona new", &usageError{"missing required <slug>"})
	}
	if !validPersonaSlugRe.MatchString(slug) {
		return e.usage("persona new", &usageError{"slug must match ^[a-z0-9][a-z0-9_-]{0,47}$"})
	}
	if strings.TrimSpace(name) == "" {
		name = strings.Title(strings.ReplaceAll(slug, "-", " ")) //nolint:staticcheck
	}
	if strings.TrimSpace(role) == "" {
		role = "Specialist"
	}
	if strings.TrimSpace(title) == "" {
		title = role
	}
	if strings.TrimSpace(domain) == "" {
		domain = role
	}
	if strings.TrimSpace(quote) == "" {
		quote = "Focused, verified, and bounded by the active Warden envelope."
	}
	if strings.TrimSpace(badge) == "" {
		badge = "CUSTOM"
	}
	if strings.TrimSpace(accent) == "" {
		accent = "#3b6ea5"
	}
	if strings.TrimSpace(pandoStore) == "" {
		pandoStore = "work"
	}
	if strings.TrimSpace(willowHandle) == "" {
		willowHandle = "@" + slug
	}
	if profile == "" {
		profile = "default"
	}
	if profile != "default" && profile != "freehand" {
		return e.usage("persona new", &usageError{"--profile must be default or freehand"})
	}

	// The envelope is read and checked before anything is made: a refused
	// persona leaves no folder behind.
	var envObj map[string]any
	if strings.TrimSpace(wardenEnvelope) != "" {
		rawEnv := strings.TrimSpace(wardenEnvelope)
		if !strings.HasPrefix(rawEnv, "{") {
			b, err := os.ReadFile(rawEnv)
			if err != nil {
				return e.fail("persona new", fmt.Errorf("read --warden-envelope: %w", err))
			}
			rawEnv = string(b)
		}
		if err := json.Unmarshal([]byte(rawEnv), &envObj); err != nil {
			return e.usage("persona new", &usageError{"--warden-envelope must be valid JSON or a JSON file path"})
		}
		if err := checkPersonaEnvelope(envObj); err != nil {
			return e.fail("persona new", err)
		}
	}

	dest := filepath.Join(e.personasDir(dir), slug)
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return e.fail("persona new", err)
	}

	portraitRef := "portraits/packs/software-factory/planner.webp"
	portrait128Ref := "portraits/packs/software-factory/planner-128.webp"
	if avatar != "" {
		if st, err := os.Stat(avatar); err == nil && !st.IsDir() {
			ext := strings.ToLower(filepath.Ext(avatar))
			if ext != ".webp" && ext != ".png" {
				return e.usage("persona new", &usageError{"--avatar file must be .webp or .png"})
			}
			b, err := os.ReadFile(avatar)
			if err != nil {
				return e.fail("persona new", err)
			}
			fname := "portrait" + ext
			if err := os.WriteFile(filepath.Join(dest, fname), b, 0o644); err != nil {
				return e.fail("persona new", err)
			}
			portraitRef = fname
			portrait128Ref = fname
		} else {
			clean := strings.TrimPrefix(strings.TrimSpace(avatar), "/")
			clean = strings.TrimPrefix(clean, "portraits/packs/")
			clean = strings.TrimSuffix(clean, ".webp")
			if strings.Count(clean, "/") == 1 {
				portraitRef = "portraits/packs/" + clean + ".webp"
				portrait128Ref = "portraits/packs/" + clean + "-128.webp"
			} else {
				portraitRef = avatar
				portrait128Ref = avatar
			}
		}
	}

	spec := personaSpec{
		SchemaVersion: 1,
		Spec:          "soulspec/v1",
		ID:            slug,
		Slug:          slug,
		Name:          name,
		Title:         title,
		Role:          role,
		Archetype:     role,
		Badge:         strings.ToUpper(badge),
		Accent:        accent,
		Domain:        domain,
		Quote:         quote,
		Command:       "sprig --persona " + slug,
		Portrait:      portraitRef,
		Portrait128:   portrait128Ref,
		PandoStore:    pandoStore,
		WillowHandle:  willowHandle,
		SprigProfile:  profile,
		Priority:      10,
		Tags:          []string{"custom", profile},
		SourceFormat:  "soulspec",
	}
	if err := writePersonaDir(dest, spec, renderSoulMD(spec, nil), envObj); err != nil {
		return e.fail("persona new", err)
	}
	e.out("Created persona %s at %s\n", slug, dest)
	return nil
}

func (e *Env) personaImport(args []string) error {
	var srcPath, format, slugOverride, dir string
	format = "auto"
	for i := 0; i < len(args); i++ {
		a := args[i]
		nextVal := func(flagName string) (string, error) {
			if idx := strings.IndexByte(a, '='); idx >= 0 {
				return a[idx+1:], nil
			}
			if i+1 >= len(args) {
				return "", &usageError{flagName + " requires a value"}
			}
			i++
			return args[i], nil
		}
		switch {
		case a == "--help" || a == "-h":
			e.out("Usage: daisugi persona import <path> [--format auto|soulspec|hermes|muse|grokbot] [--slug SLUG] [--dir DIR]\n")
			return nil
		case a == "--format" || strings.HasPrefix(a, "--format="):
			v, err := nextVal("--format")
			if err != nil {
				return e.usage("persona import", err)
			}
			format = strings.ToLower(strings.TrimSpace(v))
		case a == "--slug" || strings.HasPrefix(a, "--slug="):
			v, err := nextVal("--slug")
			if err != nil {
				return e.usage("persona import", err)
			}
			slugOverride = strings.ToLower(strings.TrimSpace(v))
		case a == "--dir" || strings.HasPrefix(a, "--dir="):
			v, err := nextVal("--dir")
			if err != nil {
				return e.usage("persona import", err)
			}
			dir = v
		case !strings.HasPrefix(a, "-") && srcPath == "":
			srcPath = a
		default:
			return e.usage("persona import", &usageError{"unknown argument: " + a})
		}
	}
	if srcPath == "" {
		return e.usage("persona import", &usageError{"missing required <path>"})
	}
	switch format {
	case "auto", "soulspec", "hermes", "muse", "grokbot":
	default:
		return e.usage("persona import", &usageError{"--format must be auto, soulspec, hermes, muse, or grokbot"})
	}

	st, err := os.Stat(srcPath)
	if err != nil {
		return e.fail("persona import", err)
	}

	detected := format
	if detected == "auto" {
		detected = detectImportFormat(srcPath, st.IsDir())
	}

	var spec personaSpec
	var soulMD string
	var wardenEnv map[string]any
	var copyPortraitsFrom string

	switch detected {
	case "soulspec":
		var err error
		spec, soulMD, wardenEnv, copyPortraitsFrom, err = importSoulSpec(srcPath, st.IsDir(), slugOverride)
		if err != nil {
			return e.fail("persona import", err)
		}
	case "hermes":
		var err error
		spec, soulMD, err = importHermes(srcPath, st.IsDir(), slugOverride)
		if err != nil {
			return e.fail("persona import", err)
		}
	case "muse":
		var err error
		spec, soulMD, copyPortraitsFrom, err = importMuse(srcPath, st.IsDir(), slugOverride)
		if err != nil {
			return e.fail("persona import", err)
		}
	case "grokbot":
		var err error
		spec, soulMD, wardenEnv, err = importGrokBot(srcPath, st.IsDir(), slugOverride)
		if err != nil {
			return e.fail("persona import", err)
		}
	default:
		return e.fail("persona import", fmt.Errorf("unsupported format %q", detected))
	}

	if slugOverride != "" {
		spec.Slug = slugOverride
		spec.ID = slugOverride
		spec.Command = "sprig --persona " + slugOverride
		spec.WillowHandle = "@" + slugOverride
	}
	if !validPersonaSlugRe.MatchString(spec.Slug) {
		return e.fail("persona import", fmt.Errorf("invalid persona slug %q", spec.Slug))
	}
	spec.SourceFormat = detected

	dest := filepath.Join(e.personasDir(dir), spec.Slug)
	if err := writePersonaDir(dest, spec, soulMD, wardenEnv); err != nil {
		return e.fail("persona import", err)
	}
	if copyPortraitsFrom != "" {
		for _, fn := range []string{"portrait.webp", "portrait-128.webp", "portrait.png"} {
			if b, err := os.ReadFile(filepath.Join(copyPortraitsFrom, fn)); err == nil {
				_ = os.WriteFile(filepath.Join(dest, fn), b, 0o644)
			}
		}
	}
	e.out("Imported %s persona %q into %s\n", detected, spec.Slug, dest)
	return nil
}

func detectImportFormat(src string, isDir bool) string {
	if isDir {
		if _, err := os.Stat(filepath.Join(src, "persona.toml")); err == nil {
			return "muse"
		}
		if _, err := os.Stat(filepath.Join(src, "muse.toml")); err == nil {
			return "muse"
		}
		if _, err := os.Stat(filepath.Join(src, "soul.json")); err == nil {
			if b, err := os.ReadFile(filepath.Join(src, "soul.json")); err == nil && strings.Contains(strings.ToLower(string(b)), `"muse"`) {
				return "muse"
			}
			return "soulspec"
		}
		if _, err := os.Stat(filepath.Join(src, "SOUL.md")); err == nil {
			return "hermes"
		}
		entries, _ := os.ReadDir(src)
		for _, ent := range entries {
			low := strings.ToLower(ent.Name())
			if strings.HasSuffix(low, ".yaml") || strings.HasSuffix(low, ".yml") || strings.HasSuffix(low, ".json") {
				return detectImportFormat(filepath.Join(src, ent.Name()), false)
			}
		}
		return "hermes"
	}
	low := strings.ToLower(filepath.Base(src))
	if low == "soul.md" || strings.HasSuffix(low, ".md") {
		return "hermes"
	}
	if strings.HasSuffix(low, ".toml") {
		return "muse"
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		return "soulspec"
	}
	text := string(raw)
	lowText := strings.ToLower(text)
	if strings.Contains(lowText, "bot_name") || strings.Contains(lowText, "profile_description") || strings.Contains(lowText, "approval_rules") || strings.Contains(lowText, "routines") {
		return "grokbot"
	}
	if strings.Contains(lowText, `"spec"`) || strings.Contains(lowText, "soulspec") {
		return "soulspec"
	}
	if strings.HasSuffix(low, ".yaml") || strings.HasSuffix(low, ".yml") {
		return "grokbot"
	}
	return "soulspec"
}

func slugifyCLI(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	prevDash := false
	for _, r := range low {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" || !((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= '0' && s[0] <= '9')) {
		s = "imported-persona"
	}
	if len(s) > 48 {
		s = strings.TrimRight(s[:48], "-")
	}
	return s
}

func parseMarkdownPersona(slug, text string) (name, title, quote, domain string) {
	name = strings.ReplaceAll(slug, "-", " ")
	if len(name) > 0 {
		name = strings.ToUpper(name[:1]) + name[1:]
	}
	title = "Persona"
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "# ") {
			h := strings.TrimSpace(strings.TrimPrefix(line, "# "))
			if idx := strings.Index(h, "("); idx > 0 && strings.HasSuffix(h, ")") {
				name = strings.TrimSpace(h[:idx])
				title = strings.TrimSpace(h[idx+1 : len(h)-1])
			} else if h != "" {
				name = h
			}
		} else if strings.HasPrefix(line, "> ") && quote == "" {
			quote = strings.TrimSpace(strings.TrimPrefix(line, "> "))
		} else if strings.HasPrefix(strings.ToLower(line), "- **domain:**") && domain == "" {
			domain = strings.TrimSpace(line[len("- **domain:**"):])
		} else if strings.HasPrefix(strings.ToLower(line), "**title:**") && title == "Persona" {
			title = strings.TrimSpace(line[len("**title:**"):])
		}
	}
	if quote == "" {
		for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
			line := strings.TrimSpace(raw)
			if line != "" && !strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "<!--") && !strings.HasPrefix(line, "-") {
				if len(line) > 140 {
					line = line[:140]
				}
				quote = line
				break
			}
		}
	}
	return name, title, quote, domain
}

func importSoulSpec(src string, isDir bool, slugOverride string) (personaSpec, string, map[string]any, string, error) {
	var pdir, jsonPath, mdPath string
	if isDir {
		pdir = src
		jsonPath = filepath.Join(src, "soul.json")
		mdPath = filepath.Join(src, "SOUL.md")
	} else {
		pdir = filepath.Dir(src)
		if strings.HasSuffix(strings.ToLower(src), ".json") {
			jsonPath = src
			mdPath = filepath.Join(pdir, "SOUL.md")
		} else {
			mdPath = src
			jsonPath = filepath.Join(pdir, "soul.json")
		}
	}
	rawJSON, errJSON := os.ReadFile(jsonPath)
	rawMD, errMD := os.ReadFile(mdPath)
	if errJSON != nil && errMD != nil {
		return personaSpec{}, "", nil, "", fmt.Errorf("no soul.json or SOUL.md found at %s", src)
	}
	baseSlug := slugOverride
	if baseSlug == "" {
		if isDir {
			baseSlug = slugifyCLI(filepath.Base(src))
		} else {
			baseSlug = slugifyCLI(strings.TrimSuffix(filepath.Base(src), filepath.Ext(src)))
		}
	}
	spec := personaSpec{
		SchemaVersion: 1,
		Spec:          "soulspec/v1",
		ID:            baseSlug,
		Slug:          baseSlug,
		Badge:         "SOULSPEC",
		Accent:        "#3b6ea5",
		PandoStore:    "work",
		SprigProfile:  "default",
		Priority:      20,
	}
	if errJSON == nil {
		if err := json.Unmarshal(rawJSON, &spec); err != nil {
			return personaSpec{}, "", nil, "", fmt.Errorf("parse soul.json: %w", err)
		}
	}
	if spec.Slug == "" {
		if spec.ID != "" {
			spec.Slug = slugifyCLI(spec.ID)
		} else {
			spec.Slug = baseSlug
		}
	}
	if spec.ID == "" {
		spec.ID = spec.Slug
	}
	soulMD := string(rawMD)
	if errMD != nil {
		soulMD = renderSoulMD(spec, nil)
	}
	mdName, mdTitle, mdQuote, mdDomain := parseMarkdownPersona(spec.Slug, soulMD)
	if spec.Name == "" {
		spec.Name = mdName
	}
	if spec.Title == "" {
		spec.Title = mdTitle
	}
	if spec.Role == "" {
		spec.Role = spec.Title
	}
	if spec.Quote == "" {
		spec.Quote = mdQuote
	}
	if spec.Domain == "" {
		spec.Domain = mdDomain
	}
	if spec.Command == "" {
		spec.Command = "sprig --persona " + spec.Slug
	}
	if spec.WillowHandle == "" {
		spec.WillowHandle = "@" + spec.Slug
	}
	if spec.PandoStore == "" {
		spec.PandoStore = "work"
	}
	if spec.SprigProfile == "" {
		spec.SprigProfile = "default"
	}
	envObj, err := personaEnvelopeIn(pdir)
	if err != nil {
		return personaSpec{}, "", nil, "", err
	}
	return spec, soulMD, envObj, pdir, nil
}

func importHermes(src string, isDir bool, slugOverride string) (personaSpec, string, error) {
	mdPath := src
	if isDir {
		mdPath = filepath.Join(src, "SOUL.md")
	}
	raw, err := os.ReadFile(mdPath)
	if err != nil {
		return personaSpec{}, "", err
	}
	body := string(raw)
	slug := slugOverride
	if slug == "" {
		if isDir {
			slug = slugifyCLI(filepath.Base(src))
		} else {
			base := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))
			if strings.EqualFold(base, "soul") {
				slug = slugifyCLI(filepath.Base(filepath.Dir(src)))
			} else {
				slug = slugifyCLI(base)
			}
		}
	}
	if slug == "" || slug == "hermes" || strings.HasPrefix(slug, ".") {
		slug = "hermes-agent"
	}
	name, title, quote, domain := parseMarkdownPersona(slug, body)
	if strings.Contains(body, "Hermes Agent") && name == strings.ReplaceAll(slug, "-", " ") {
		name = "Hermes Agent"
		title = "Direct Stateless Agent"
	}
	spec := personaSpec{
		SchemaVersion: 1,
		Spec:          "soulspec/v1",
		ID:            slug,
		Slug:          slug,
		Name:          name,
		Title:         title,
		Role:          title,
		Archetype:     "Hermes Persona",
		Badge:         "HERMES",
		Accent:        "#2d7d9a",
		Domain:        firstNonEmptyCLI(domain, "Imported from Hermes SOUL.md"),
		Quote:         firstNonEmptyCLI(quote, "Direct, concise, and verified."),
		Command:       "sprig --persona " + slug,
		Portrait:      "portraits/packs/software-factory/planner.webp",
		Portrait128:   "portraits/packs/software-factory/planner-128.webp",
		PandoStore:    "work",
		WillowHandle:  "@" + slug,
		SprigProfile:  "default",
		Priority:      25,
		Tags:          []string{"hermes", "imported"},
	}
	return spec, body, nil
}

func parseSimpleKV(text string) map[string]string {
	out := map[string]string{}
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[") {
			continue
		}
		var sep string
		if strings.Contains(line, "=") {
			sep = "="
		} else if strings.Contains(line, ":") {
			sep = ":"
		} else {
			continue
		}
		k, v, ok := strings.Cut(line, sep)
		if !ok {
			continue
		}
		key := strings.ToLower(strings.Trim(strings.TrimSpace(k), `"'`))
		val := strings.Trim(strings.TrimSpace(v), `"'`)
		if key != "" && val != "" {
			out[key] = val
		}
	}
	return out
}

func importMuse(src string, isDir bool, slugOverride string) (personaSpec, string, string, error) {
	pdir := src
	if !isDir {
		pdir = filepath.Dir(src)
	}
	meta := map[string]string{}
	for _, cand := range []string{src, filepath.Join(pdir, "persona.toml"), filepath.Join(pdir, "muse.toml")} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() && strings.HasSuffix(strings.ToLower(cand), ".toml") {
			if b, err := os.ReadFile(cand); err == nil {
				for k, v := range parseSimpleKV(string(b)) {
					meta[k] = v
				}
			}
		}
	}
	var spec personaSpec
	if b, err := os.ReadFile(filepath.Join(pdir, "soul.json")); err == nil {
		_ = json.Unmarshal(b, &spec)
	}
	var soulMD string
	for _, cand := range []string{filepath.Join(pdir, "SOUL.md"), filepath.Join(pdir, "identity.md")} {
		if b, err := os.ReadFile(cand); err == nil {
			soulMD = string(b)
			break
		}
	}
	slug := firstNonEmptyCLI(slugOverride, spec.Slug, spec.ID, meta["slug"], meta["id"], slugifyCLI(filepath.Base(pdir)))
	name := firstNonEmptyCLI(spec.Name, meta["name"], slug)
	title := firstNonEmptyCLI(spec.Title, meta["title"], meta["role"], "Muse Persona")
	domain := firstNonEmptyCLI(spec.Domain, meta["domain"], "Imported from Muse/OpenClaw persona")
	quote := firstNonEmptyCLI(spec.Quote, meta["quote"], "Structured Muse/OpenClaw persona running under openDaisugi Warden.")
	spec = personaSpec{
		SchemaVersion: 1,
		Spec:          "soulspec/v1",
		ID:            slug,
		Slug:          slug,
		Name:          name,
		Title:         title,
		Role:          firstNonEmptyCLI(spec.Role, meta["role"], title),
		Archetype:     firstNonEmptyCLI(spec.Archetype, "Muse Persona"),
		Badge:         firstNonEmptyCLI(spec.Badge, "MUSE"),
		Accent:        firstNonEmptyCLI(spec.Accent, "#4e8a6e"),
		Domain:        domain,
		Quote:         quote,
		Command:       "sprig --persona " + slug,
		Portrait:      firstNonEmptyCLI(spec.Portrait, "portraits/packs/craft-studio/design-director.webp"),
		Portrait128:   firstNonEmptyCLI(spec.Portrait128, "portraits/packs/craft-studio/design-director-128.webp"),
		PandoStore:    firstNonEmptyCLI(spec.PandoStore, meta["pando_store"], "work"),
		WillowHandle:  firstNonEmptyCLI(spec.WillowHandle, "@"+slug),
		SprigProfile:  firstNonEmptyCLI(spec.SprigProfile, meta["sprig_profile"], "default"),
		Priority:      25,
		Tags:          []string{"muse", "openclaw", "imported"},
	}
	if strings.TrimSpace(soulMD) == "" {
		soulMD = renderSoulMD(spec, nil)
	}
	return spec, soulMD, pdir, nil
}

type grokBotDoc struct {
	BotName            string   `json:"bot_name"`
	Name               string   `json:"name"`
	Title              string   `json:"title"`
	ProfileDescription string   `json:"profile_description"`
	Instructions       string   `json:"instructions"`
	Integrations       []string `json:"integrations"`
	Skills             []string `json:"skills"`
	ApprovalRules      []string `json:"approval_rules"`
}

func isOutboundName(name string) bool {
	low := strings.ToLower(name)
	for _, kw := range outboundKeywords {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func parseGrokBotDoc(raw []byte) (grokBotDoc, error) {
	var doc grokBotDoc
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal(raw, &doc); err != nil {
			return doc, err
		}
		return doc, nil
	}
	// Minimal stdlib YAML parser matching Grok Bot blueprint shape
	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	section := ""
	var blockBuf []string
	flushBlock := func() {
		if section == "profile_description" && len(blockBuf) > 0 {
			doc.ProfileDescription = strings.TrimSpace(strings.Join(blockBuf, "\n"))
			blockBuf = nil
		}
	}
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			if section == "profile_description" && len(blockBuf) > 0 {
				blockBuf = append(blockBuf, "")
			}
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") && !strings.HasPrefix(t, "-") {
			flushBlock()
			section = ""
			k, v, ok := strings.Cut(t, ":")
			if !ok {
				continue
			}
			key := strings.ToLower(strings.TrimSpace(k))
			val := strings.Trim(strings.TrimSpace(v), `"'`)
			switch key {
			case "bot_name":
				doc.BotName = val
			case "name":
				doc.Name = val
			case "title":
				doc.Title = val
			case "profile_description", "instructions":
				if val == "|" || val == ">" || val == "" {
					section = "profile_description"
				} else {
					doc.ProfileDescription = val
				}
			case "integrations", "skills", "approval_rules":
				section = key
			}
			continue
		}
		if section == "profile_description" {
			blockBuf = append(blockBuf, strings.TrimSpace(line))
			continue
		}
		if strings.HasPrefix(t, "- ") {
			item := strings.Trim(strings.TrimSpace(strings.TrimPrefix(t, "- ")), `"'`)
			if strings.HasPrefix(strings.ToLower(item), "name:") {
				item = strings.Trim(strings.TrimSpace(item[5:]), `"'`)
			}
			switch section {
			case "integrations":
				doc.Integrations = append(doc.Integrations, item)
			case "skills":
				doc.Skills = append(doc.Skills, item)
			case "approval_rules":
				doc.ApprovalRules = append(doc.ApprovalRules, item)
			}
		}
	}
	flushBlock()
	return doc, nil
}

func importGrokBot(src string, isDir bool, slugOverride string) (personaSpec, string, map[string]any, error) {
	file := src
	if isDir {
		entries, err := os.ReadDir(src)
		if err != nil {
			return personaSpec{}, "", nil, err
		}
		for _, ent := range entries {
			low := strings.ToLower(ent.Name())
			if strings.HasSuffix(low, ".yaml") || strings.HasSuffix(low, ".yml") || strings.HasSuffix(low, ".json") {
				file = filepath.Join(src, ent.Name())
				break
			}
		}
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return personaSpec{}, "", nil, err
	}
	doc, err := parseGrokBotDoc(raw)
	if err != nil {
		return personaSpec{}, "", nil, fmt.Errorf("parse grokbot template: %w", err)
	}
	botName := firstNonEmptyCLI(doc.BotName, doc.Name, "Imported Bot")
	title := firstNonEmptyCLI(doc.Title, "Sovereign local port of "+botName)
	desc := firstNonEmptyCLI(doc.ProfileDescription, doc.Instructions, "Local sovereign agent imported from a Grok Bot blueprint.")
	slug := firstNonEmptyCLI(slugOverride, slugifyCLI(botName))

	allowed := []string{"pando/view", "pando/zoom", "pando/recall", "pando/date"}
	var quarantined []string
	for _, integ := range doc.Integrations {
		if isOutboundName(integ) {
			quarantined = append(quarantined, integ)
		} else {
			allowed = append(allowed, strings.ToLower(strings.ReplaceAll(integ, " ", "_"))+"/read")
		}
	}
	for _, sk := range doc.Skills {
		if isOutboundName(sk) {
			quarantined = append(quarantined, sk)
		}
	}
	if len(quarantined) == 0 {
		quarantined = []string{"send_email", "submit_foia", "post_comment", "file_records_request"}
	}
	sort.Strings(allowed)
	sort.Strings(quarantined)

	invItems := make([]map[string]any, 0, len(quarantined))
	for _, q := range quarantined {
		invItems = append(invItems, map[string]any{"op": "not_equals", "path": "type", "value": q})
	}
	wardenEnv := map[string]any{
		"generated_by": "daisugi-persona-import:" + slug,
		"task":         fmt.Sprintf("Sovereign openDaisugi port of Grok Bot %q: %s", botName, title),
		"stakes":       "high",
		"summary":      fmt.Sprintf("%s: local read/draft allowed; outbound sends require approval", botName),
		"permissions": map[string]any{
			"file_read":            []string{"**/" + slug + "/**"},
			"file_write":           []string{"**/" + slug + "/drafts/**", "**/" + slug + "/state/**"},
			"network":              true,
			"network_hosts":        []string{},
			"shell":                false,
			"shell_allowlist":      []string{},
			"mcp_allowlist":        allowed,
			"max_execution_time_s": 60,
			"max_output_size_mb":   10,
		},
		"invariants": []map[string]any{
			{
				"type":        "no_autonomous_outbound_send",
				"description": "Every outbound action requires explicit human eyes and one-call Warden approval.",
				"enforce":     true,
				"expr": map[string]any{
					"op":   "forall_steps",
					"pred": map[string]any{"op": "and", "items": invItems},
				},
			},
		},
	}

	spec := personaSpec{
		SchemaVersion: 1,
		Spec:          "soulspec/v1",
		ID:            slug,
		Slug:          slug,
		Name:          botName,
		Title:         title,
		Role:          title,
		Archetype:     "Grok Bot Sovereign Port",
		Badge:         "GROKBOT",
		Accent:        "#a8382b",
		Domain:        desc,
		Quote:         "Local read and draft allowed; every outbound action waits for human Warden approval.",
		Command:       "sprig --persona " + slug,
		Portrait:      "portraits/packs/software-factory/warden-auditor.webp",
		Portrait128:   "portraits/packs/software-factory/warden-auditor-128.webp",
		PandoStore:    slug,
		WillowHandle:  "@" + slug,
		SprigProfile:  "default",
		Priority:      20,
		Tags:          []string{"grokbot", "imported", "quarantined-outbound"},
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# %s (%s)\n\n", botName, title)
	fmt.Fprintf(&b, "- **Slug:** `%s`\n- **Isolated Pando Store:** `%s`\n\n## Mission & Instructions\n\n%s\n\n## Skills\n\n", slug, slug, desc)
	if len(doc.Skills) == 0 {
		b.WriteString("- Core analysis and local drafting workflow\n")
	} else {
		for _, sk := range doc.Skills {
			fmt.Fprintf(&b, "- %s\n", sk)
		}
	}
	b.WriteString("\n## Hard Warden Approval Boundaries\n\n")
	if len(doc.ApprovalRules) == 0 {
		b.WriteString("- Nothing goes out without explicit human approval.\n")
	} else {
		for _, r := range doc.ApprovalRules {
			fmt.Fprintf(&b, "- %s\n", r)
		}
	}
	fmt.Fprintf(&b, "\nQuarantined outbound actions: `%s`.\n", strings.Join(quarantined, "`, `"))
	return spec, b.String(), wardenEnv, nil
}

func (e *Env) personaExport(args []string) error {
	var slug, format, outDir, dir string
	format = "soulspec"
	for i := 0; i < len(args); i++ {
		a := args[i]
		nextVal := func(flagName string) (string, error) {
			if idx := strings.IndexByte(a, '='); idx >= 0 {
				return a[idx+1:], nil
			}
			if i+1 >= len(args) {
				return "", &usageError{flagName + " requires a value"}
			}
			i++
			return args[i], nil
		}
		switch {
		case a == "--help" || a == "-h":
			e.out("Usage: daisugi persona export <slug> --format soulspec|hermes|muse|grokbot --out <dir> [--dir DIR]\n")
			return nil
		case a == "--format" || strings.HasPrefix(a, "--format="):
			v, err := nextVal("--format")
			if err != nil {
				return e.usage("persona export", err)
			}
			format = strings.ToLower(strings.TrimSpace(v))
		case a == "--out" || strings.HasPrefix(a, "--out="):
			v, err := nextVal("--out")
			if err != nil {
				return e.usage("persona export", err)
			}
			outDir = v
		case a == "--dir" || strings.HasPrefix(a, "--dir="):
			v, err := nextVal("--dir")
			if err != nil {
				return e.usage("persona export", err)
			}
			dir = v
		case !strings.HasPrefix(a, "-") && slug == "":
			slug = strings.ToLower(strings.TrimSpace(a))
		default:
			return e.usage("persona export", &usageError{"unknown argument: " + a})
		}
	}
	if slug == "" || outDir == "" {
		return e.usage("persona export", &usageError{"required: <slug> and --out <dir>"})
	}
	if !validPersonaSlugRe.MatchString(slug) {
		return e.usage("persona export", &usageError{"invalid slug"})
	}
	switch format {
	case "soulspec", "hermes", "muse", "grokbot":
	default:
		return e.usage("persona export", &usageError{"--format must be soulspec, hermes, muse, or grokbot"})
	}

	pdir := filepath.Join(e.personasDir(dir), slug)
	spec, ok := readPersonaSpecDir(pdir, slug)
	if !ok {
		return e.fail("persona export", fmt.Errorf("persona %q not found in %s", slug, e.personasDir(dir)))
	}
	soulMD := ""
	if b, err := os.ReadFile(filepath.Join(pdir, "SOUL.md")); err == nil {
		soulMD = string(b)
	} else {
		soulMD = renderSoulMD(spec, nil)
	}

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return e.fail("persona export", err)
	}

	switch format {
	case "soulspec":
		envObj, err := personaEnvelopeIn(pdir)
		if err != nil {
			return e.fail("persona export", err)
		}
		if err := writePersonaDir(outDir, spec, soulMD, envObj); err != nil {
			return e.fail("persona export", err)
		}
		for _, fn := range []string{"portrait.webp", "portrait-128.webp", "portrait.png"} {
			if b, err := os.ReadFile(filepath.Join(pdir, fn)); err == nil {
				_ = os.WriteFile(filepath.Join(outDir, fn), b, 0o644)
			}
		}
	case "hermes":
		if err := os.WriteFile(filepath.Join(outDir, "SOUL.md"), []byte(soulMD), 0o644); err != nil {
			return e.fail("persona export", err)
		}
		cfg := fmt.Sprintf("# Hermes-compatible persona config exported from openDaisugi\npersona: %s\nname: %q\npando_store: %q\nsprig_profile: %q\n", spec.Slug, spec.Name, spec.PandoStore, spec.SprigProfile)
		if err := os.WriteFile(filepath.Join(outDir, "config.yaml"), []byte(cfg), 0o644); err != nil {
			return e.fail("persona export", err)
		}
	case "muse":
		if err := writePersonaDir(outDir, spec, soulMD, nil); err != nil {
			return e.fail("persona export", err)
		}
		toml := fmt.Sprintf("# Muse / OpenClaw persona metadata\nid = %q\nname = %q\ntitle = %q\nrole = %q\ndomain = %q\nquote = %q\npando_store = %q\nsprig_profile = %q\n",
			spec.Slug, spec.Name, spec.Title, spec.Role, spec.Domain, spec.Quote, spec.PandoStore, spec.SprigProfile)
		if err := os.WriteFile(filepath.Join(outDir, "persona.toml"), []byte(toml), 0o644); err != nil {
			return e.fail("persona export", err)
		}
	case "grokbot":
		yamlText := fmt.Sprintf(
			"bot_name: %q\ntitle: %q\nprofile_description: |\n  %s\nintegrations:\n  - pando_memory\nskills:\n  - %q\napproval_rules:\n  - \"Every outbound action requires explicit human Warden approval.\"\n",
			spec.Name, spec.Title, strings.ReplaceAll(strings.TrimSpace(spec.Domain), "\n", "\n  "), spec.Role,
		)
		if err := os.WriteFile(filepath.Join(outDir, slug+".grokbot.yaml"), []byte(yamlText), 0o644); err != nil {
			return e.fail("persona export", err)
		}
		envObj, err := personaEnvelopeIn(pdir)
		if err != nil {
			return e.fail("persona export", err)
		}
		if envObj != nil {
			envRaw, _ := json.MarshalIndent(envObj, "", "  ")
			if err := os.WriteFile(filepath.Join(outDir, "warden-envelope.json"), append(envRaw, '\n'), 0o644); err != nil {
				return e.fail("persona export", err)
			}
		}
	}

	e.out("Exported persona %q (%s) to %s\n", slug, format, outDir)
	return nil
}

func firstNonEmptyCLI(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
