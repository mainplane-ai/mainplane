// Build prints the catalog: source.json, our choices, filled in with each
// model's name, limits, input and prices from models.dev. It fails on a
// preset models.dev does not have or marks deprecated, or an effort the model does not take. A
// variant, such as a fast mode, is the model's preset again with params of its
// own and a price that is the model's models.dev price times the multiplier
// source.json gives with its source, since models.dev lists none. An
// OpenRouter model whose price changes by time of day costs its peak price,
// from OpenRouter, since models.dev holds whichever price held when it looked.
// DeepSeek's models on its own API and on OpenCode Go cost their peak price too,
// twice what models.dev has. OpenCode Go publishes what its plan is worth on
// each model, so its presets have their multiple from there.
//
//	go run ./pkg/catalog/build > catalog.json
package main

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/catalog"
	"github.com/mainplane-ai/mainplane/pkg/provider"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

const (
	modelsDev       = "https://models.dev/api.json"
	openRouterPrice = "https://openrouter.ai/api/v1/models"
	goModels        = "https://opencode.ai/inference/go/v1/models"
)

// goFee is the USD a month of OpenCode Go, its smallest plan (opencode.ai/docs/go,
// 2026-12-29). A key does not say its plan. Go Plus is worth half to all of Go's
// multiple on a model.
const goFee = 10

// contextLimit caps every preset's context: past it a session costs more per
// step than it gains, and /continue starts over with a summary.
const contextLimit = 250_000

// media are the types each models.dev input modality may mean. A preset
// takes the ones its shape's code sends as media.
var media = map[string][]string{
	"image": {"image/jpeg", "image/png", "image/gif", "image/webp"},
	"pdf":   {"application/pdf"},
	"audio": {"audio/mpeg", "audio/wav", "audio/wave", "audio/aiff"}, // WAV has two names: audio/wave from content sniffing (read), audio/wav from a file extension
	"video": {"video/mp4", "video/webm"},
}

//go:embed source.json
var sourceJSON []byte

type source struct {
	Providers map[string]struct {
		catalog.Provider
		ModelsDev string `json:"models_dev"`
	} `json:"providers"`
	Params  map[string]map[string]any `json:"params"` // by provider: what every preset of it sends
	Effort  map[string]map[string]any `json:"effort"` // by provider: the params an effort is, "$" the value
	Presets []sourcePreset            `json:"presets"`
}

type sourcePreset struct {
	Provider string         `json:"provider"`
	Model    string         `json:"model"`
	Effort   string         `json:"effort"`    // the one the provider uses when none is sent
	EffortAs map[string]any `json:"effort_as"` // the params an effort is for this preset, where not its provider's: a provider that serves several labs' models
	Tools    string         `json:"tools"`
	Variant  string         `json:"variant"`         // the id suffix and name suffix: provider/model:variant, "<name> <Variant>"
	Params   map[string]any `json:"params"`          // this preset's own, merged over the provider's and the effort's
	Price    float64        `json:"price"`           // a variant's price as a multiple of the model's
	Source   string         `json:"price_source"`    // where a variant's price is published
	Multiple float64        `json:"multiple"`        // on a plan: a full month's use at list price over the plan's fee
	MultSrc  string         `json:"multiple_source"` // where the multiple is published, and when it was read
	Audio    bool           `json:"audio"`           // lists the audio its envelope takes, on a shape other than google: harnesses before v0.6.10 refuse it there
	Default  bool           `json:"default"`         // the provider's model for a new session when none is chosen: its smallest one that every plan of it can use: most people never change it
}

type devProvider struct {
	Models map[string]model `json:"models"`
}

type model struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Limit  struct {
		Context int `json:"context"`
	} `json:"limit"`
	Modalities struct {
		Input []string `json:"input"`
	} `json:"modalities"`
	Cost      devCost `json:"cost"`
	Reasoning []struct {
		Type   string   `json:"type"`
		Values []string `json:"values"`
	} `json:"reasoning_options"`
}

// devCost is a price in models.dev, which writes a tier's size otherwise.
type devCost struct {
	catalog.Rates
	Tiers []struct {
		catalog.Rates
		Tier struct {
			Type string `json:"type"`
			Size int    `json:"size"`
		} `json:"tier"`
	} `json:"tiers"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "catalog:", err)
		os.Exit(1)
	}
}

func run() error {
	var src source
	if err := json.Unmarshal(sourceJSON, &src); err != nil {
		return err
	}
	var dev map[string]devProvider
	if err := get(modelsDev, &dev); err != nil {
		return err
	}
	peak, err := peakPrices()
	if err != nil {
		return err
	}
	for id, c := range peak {
		if m, ok := dev["openrouter"].Models[id]; ok {
			m.Cost = devCost{Rates: c}
			dev["openrouter"].Models[id] = m
		}
	}
	limits, err := goLimits()
	if err != nil {
		return err
	}
	c := catalog.Catalog{Version: time.Now().UTC().Format(time.RFC3339), Providers: map[string]catalog.Provider{}, Presets: map[string]catalog.Preset{}, Groups: map[string][]string{}}
	for id, p := range src.Providers {
		if p.Shape == "openai-chat" && !slices.Contains(provider.KeyedURLs, p.URL) {
			return fmt.Errorf("%s: %q is not in provider.KeyedURLs, so it would get no prompt_cache_key", id, p.URL)
		}
		c.Providers[id] = p.Provider
	}
	defaults := map[string]string{}
	for _, s := range src.Presets {
		if src.Providers[s.Provider].Group == "opencode-go" {
			if limits[s.Model] == 0 {
				return fmt.Errorf("%s/%s: no monthly limit in %s", s.Provider, s.Model, goModels)
			}
			s.Multiple, s.MultSrc = limits[s.Model]/goFee, goModels
		}
		pr, err := preset(src, dev, s)
		if err != nil {
			return err
		}
		id := s.Provider + "/" + s.Model
		if s.Variant != "" {
			id += ":" + s.Variant
		}
		if _, dup := c.Presets[id]; dup {
			return fmt.Errorf("%s: twice in source.json", id)
		}
		c.Presets[id] = pr
		c.Groups[catalog.SelfHosted] = append(c.Groups[catalog.SelfHosted], id)
		if s.Default {
			if d, twice := defaults[s.Provider]; twice {
				return fmt.Errorf("%s: a second default for %s, after %s", id, s.Provider, d)
			}
			defaults[s.Provider] = id
			c.Groups["self-hosted-default"] = append(c.Groups["self-hosted-default"], id)
		}
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	return out.Encode(c)
}

func get(url string, v any) error {
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

// peakPrices are OpenRouter's models whose price changes by time of day, each
// at its dearest window: a cheaper one is an off-peak discount.
func peakPrices() (map[string]catalog.Rates, error) {
	var or struct {
		Data []struct {
			ID      string `json:"id"`
			Pricing struct {
				Overrides []struct {
					Start      *int     `json:"utc_start"`
					Days       []string `json:"utc_days"`
					Prompt     float64  `json:"prompt,string"`
					Completion float64  `json:"completion,string"`
					CacheRead  float64  `json:"input_cache_read,string"`
					CacheWrite float64  `json:"input_cache_write,string"`
				} `json:"overrides"`
			} `json:"pricing"`
		} `json:"data"`
	}
	if err := get(openRouterPrice, &or); err != nil {
		return nil, err
	}
	perM := func(v float64) float64 { return math.Round(v*1e12) / 1e6 } // OpenRouter prices a token
	peak := map[string]catalog.Rates{}
	for _, m := range or.Data {
		for _, o := range m.Pricing.Overrides {
			if (o.Start != nil || o.Days != nil) && perM(o.Prompt) >= peak[m.ID].Input {
				peak[m.ID] = catalog.Rates{Input: perM(o.Prompt), Output: perM(o.Completion), CacheRead: perM(o.CacheRead), CacheWrite: perM(o.CacheWrite)}
			}
		}
	}
	return peak, nil
}

// goLimits are the USD at list price that a month of OpenCode Go covers when it
// is all of one model, by model.
func goLimits() (map[string]float64, error) {
	var list struct {
		Data []struct {
			ID string `json:"id"`
			Go struct {
				MonthlyUsage struct {
					Go float64 `json:"go"`
				} `json:"monthly_usage"`
			} `json:"go"`
		} `json:"data"`
	}
	if err := get(goModels, &list); err != nil {
		return nil, err
	}
	limits := map[string]float64{}
	for _, m := range list.Data {
		limits[m.ID] = m.Go.MonthlyUsage.Go
	}
	return limits, nil
}

// preset is the catalog's preset for one in source.json.
func preset(src source, dev map[string]devProvider, s sourcePreset) (catalog.Preset, error) {
	p, ok := src.Providers[s.Provider]
	if !ok {
		return catalog.Preset{}, fmt.Errorf("%s/%s: no provider %s", s.Provider, s.Model, s.Provider)
	}
	m, ok := dev[p.ModelsDev].Models[s.Model]
	if !ok {
		return catalog.Preset{}, fmt.Errorf("%s/%s: not in models.dev %s", s.Provider, s.Model, p.ModelsDev)
	}
	if m.Status == "deprecated" {
		return catalog.Preset{}, fmt.Errorf("%s/%s: deprecated in models.dev %s", s.Provider, s.Model, p.ModelsDev)
	}
	envelope := provider.Shapes[p.Shape](provider.Config{}).Envelope
	limit := min(contextLimit, m.Limit.Context)
	billed, share, list, err := prices(p.Plan, s, m.Cost, limit)
	if err != nil {
		return catalog.Preset{}, err
	}
	pr := catalog.Preset{Name: m.Name, Provider: s.Provider, Model: s.Model, Tools: cmp.Or(s.Tools, "default"), ContextLimit: limit, Input: []string{}, Cost: billed, PlanCost: share, ListCost: list}
	for _, mod := range m.Modalities.Input {
		for _, t := range media[mod] {
			if listed(envelope, p.Shape, t, s.Audio) {
				pr.Input = append(pr.Input, t)
			}
		}
	}
	if (s.Variant == "") != (s.Price == 0) || (s.Variant == "") != (s.Source == "") {
		return catalog.Preset{}, fmt.Errorf("%s/%s: a variant, and only a variant, has price and price_source", s.Provider, s.Model)
	}
	if s.Variant != "" {
		pr.Name += " " + strings.ToUpper(s.Variant[:1]) + s.Variant[1:]
	}
	params := merge(map[string]any{}, src.Params[s.Provider])
	if s.Effort != "" {
		var levels []string
		for _, r := range m.Reasoning {
			if r.Type == "effort" {
				levels = r.Values
			}
		}
		if !slices.Contains(levels, s.Effort) {
			return catalog.Preset{}, fmt.Errorf("%s/%s: effort %q is not one of %v", s.Provider, s.Model, s.Effort, levels)
		}
		set := catalog.Setting{Name: "effort"}
		as := effortAs(src, s)
		for _, l := range levels {
			v, err := effort(as, l)
			if err != nil {
				return catalog.Preset{}, err
			}
			set.Values = append(set.Values, catalog.Value{Name: l, Params: raw(v)})
			if l == s.Effort {
				params = merge(params, v)
			}
		}
		pr.Settings = []catalog.Setting{set}
	}
	pr.Params = raw(merge(params, s.Params))
	return pr, nil
}

// prices are preset s's cost, plan_cost and list_cost. On a plan nothing is
// billed, and the use takes up its list price over the plan's multiple of the
// fee; with no multiple there is no estimate.
func prices(plan bool, s sourcePreset, c devCost, limit int) (billed, share, list catalog.Cost, err error) {
	if (s.Multiple == 0) != (s.MultSrc == "") || s.Multiple != 0 && !plan {
		return billed, share, list, fmt.Errorf("%s/%s: only a plan's preset has multiple, with multiple_source", s.Provider, s.Model)
	}
	if !plan {
		billed, err = cost(s, c, limit)
		return billed, share, list, err
	}
	if s.Multiple == 0 {
		return billed, share, list, nil
	}
	if list, err = cost(s, c, limit); err != nil {
		return billed, share, list, err
	}
	s.Price = cmp.Or(s.Price, 1) / s.Multiple
	share, err = cost(s, c, limit)
	return billed, share, list, err
}

// cost is c, a model's models.dev price, as preset s pays it, limit its
// context_limit. A tier of a size harnesses do not count is an error when a
// step can reach it, else left out.
func cost(s sourcePreset, c devCost, limit int) (catalog.Cost, error) {
	out := catalog.Cost{Rates: rates(s, c.Rates)}
	if s.Variant == "persistent" {
		return out, nil // a step is several requests, each priced by its own prompt
	}
	for _, t := range c.Tiers {
		known := t.Tier.Type == "context" && slices.Contains(statefile.LongPrompts, t.Tier.Size)
		if !known && t.Tier.Size < limit {
			return out, fmt.Errorf("%s/%s: price tier %s %d is not in statefile.LongPrompts", s.Provider, s.Model, t.Tier.Type, t.Tier.Size)
		}
		if known {
			out.Tiers = append(out.Tiers, catalog.Tier{Over: t.Tier.Size, Rates: rates(s, t.Rates)})
		}
	}
	slices.SortFunc(out.Tiers, func(a, b catalog.Tier) int { return a.Over - b.Over })
	return out, nil
}

// rates is r as preset s pays it. models.dev has the 5-minute cache write;
// every envelope writes Claude's cache for 1 hour, and so does openai-chat Kimi
// K3's on Moonshot's own API, which costs 2x input. A variant pays its multiple.
// models.dev has the off-peak price of DeepSeek's own API and of OpenCode Go's
// DeepSeek models, half of the peak one, and a preset has the peak price, as
// with peakPrices.
func rates(s sourcePreset, r catalog.Rates) catalog.Rates {
	if strings.Contains(s.Model, "claude") || s.Provider == "moonshot" && strings.HasPrefix(s.Model, "kimi-k3") {
		r.CacheWrite = 2 * r.Input
	}
	price := cmp.Or(s.Price, 1)
	if s.Provider == "deepseek" || s.Provider == "opencode-go" && strings.HasPrefix(s.Model, "deepseek") {
		price *= 2
	}
	times := func(v float64) float64 { return math.Round(v*price*1e6) / 1e6 } // 0.1*6 is 0.6000000000000001
	return catalog.Rates{Input: times(r.Input), Output: times(r.Output), CacheRead: times(r.CacheRead), CacheWrite: times(r.CacheWrite)}
}

// effortAs is the params an effort is for preset s: its own, else its
// provider's.
func effortAs(src source, s sourcePreset) map[string]any {
	if s.EffortAs != nil {
		return s.EffortAs
	}
	return src.Effort[s.Provider]
}

// effort is the shape's effort params with "$" made the level.
func effort(tmpl map[string]any, level string) (map[string]any, error) {
	if tmpl == nil {
		return nil, fmt.Errorf("no effort params for a provider with effort %s", level)
	}
	b, _ := json.Marshal(tmpl)
	var v map[string]any
	return v, json.Unmarshal([]byte(strings.ReplaceAll(string(b), `"$"`, `"`+level+`"`)), &v)
}

// merge copies src over dst, object into object.
func merge(dst, src map[string]any) map[string]any {
	for k, v := range src {
		if sv, ok := v.(map[string]any); ok {
			dv, _ := dst[k].(map[string]any)
			v = merge(merge(map[string]any{}, dv), sv)
		}
		dst[k] = v
	}
	return dst
}

func raw(m map[string]any) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for k, v := range m {
		out[k], _ = json.Marshal(v)
	}
	return out
}

// listed is whether a preset of shape lists input type t: its envelope takes t,
// and so did released harnesses, which refuse a preset input their envelope
// does not take. Only google took PDFs (v0.6.4 and older) and audio (v0.6.9 and
// older) there; audio lists a preset's audio anyway.
func listed(e provider.Envelope, shape, t string, audio bool) bool {
	isAudio := strings.HasPrefix(t, "audio/")
	return e.Accepts(t) && (t != "application/pdf" && !isAudio || shape == "google" || audio && isAudio)
}
