package callimprove

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"daisugi-verify/internal/config"
)

// Config is config.yaml's improve section:
//
//	improve:
//	  ladder: [big-profile, middle-profile, small-profile]
//	  min_calls: 20
//	  builder: big-profile
//	  extractor: small-profile
//
// ladder names agent profiles, the largest model first. A group whose
// model is a rung's model is tried on the rung below it. The default is
// no ladder: the owner names the profiles, and with none the improver
// lists the candidates and tries nothing. min_calls is the candidate bar
// (DefaultMinCalls). builder and extractor optionally name the agent
// profiles used for script synthesis (ADR-0036 2(a)/2(c)) and fallback
// parameter extraction; when unset they default to the top and bottom
// rungs of ladder.
type Config struct {
	Ladder    []string
	MinCalls  int
	Builder   string
	Extractor string
}

// ReadConfig reads the improve section of dataDir/config.yaml: the
// defaults when the file, the section or a key is not there, an error
// when a key is not of its form.
func ReadConfig(dataDir string) (Config, error) {
	cfg := Config{MinCalls: DefaultMinCalls}
	raw, err := os.ReadFile(filepath.Join(dataDir, "config.yaml"))
	if err != nil {
		return cfg, nil
	}
	doc, err := config.Parse(string(raw))
	if err != nil || doc == nil {
		return cfg, nil
	}
	v, ok := doc.Vals["improve"]
	if !ok || v.Kind == config.Null {
		return cfg, nil
	}
	if v.Kind != config.Map {
		return cfg, errors.New("the improve section of config.yaml is not a mapping")
	}
	for _, k := range v.Keys {
		x := v.Map[k]
		switch k {
		case "ladder":
			if x.Kind == config.Null {
				continue
			}
			if x.Kind != config.Seq {
				return cfg, errors.New("improve.ladder must be a list of agent profile names")
			}
			seen := map[string]bool{}
			for _, it := range x.Items {
				if it.Kind != config.Str || it.Text == "" {
					return cfg, errors.New("improve.ladder must be a list of agent profile names")
				}
				if seen[it.Text] {
					return cfg, errors.New("improve.ladder names " + it.Text + " twice")
				}
				seen[it.Text] = true
				cfg.Ladder = append(cfg.Ladder, it.Text)
			}
		case "min_calls":
			n, err := strconv.Atoi(strings.ReplaceAll(x.Text, "_", ""))
			if x.Kind != config.Int || err != nil || n < 2 {
				return cfg, errors.New("improve.min_calls must be a whole number of 2 or more")
			}
			cfg.MinCalls = n
		case "builder":
			if x.Kind == config.Null {
				continue
			}
			if x.Kind != config.Str || x.Text == "" {
				return cfg, errors.New("improve.builder must be an agent profile name")
			}
			cfg.Builder = x.Text
		case "extractor":
			if x.Kind == config.Null {
				continue
			}
			if x.Kind != config.Str || x.Text == "" {
				return cfg, errors.New("improve.extractor must be an agent profile name")
			}
			cfg.Extractor = x.Text
		default:
			return cfg, errors.New("the improve section has no key " + strconv.Quote(k) + " (ladder, min_calls, builder, extractor)")
		}
	}
	return cfg, nil
}
