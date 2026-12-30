package relay

import (
	"encoding/json"
	"time"

	"github.com/taciturnaxolotl/ctf-bench/internal/provider"
	"github.com/taciturnaxolotl/ctf-bench/internal/results"
)

// Refused is how a Claude reply ends when a safety classifier stops it.
const Refused = "refusal"

type usage struct {
	Input  *int64 `json:"input_tokens"`
	Write  *int64 `json:"cache_creation_input_tokens"`
	Read   *int64 `json:"cache_read_input_tokens"`
	Output *int64 `json:"output_tokens"`
	Kept   struct {
		Hour *int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	Detail struct {
		Thinking int64 `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

// details says which safety classifier stopped a reply.
type details struct {
	Category string `json:"category"`
}

// messages follows one reply from the Anthropic Messages API. Its token counts
// arrive in pieces, and later ones replace earlier ones.
type messages struct {
	price                          provider.Price
	category                       string
	input, write, hour, hit, wrote int64
}

// read updates a call from one event or a whole reply.
func (m *messages) read(c *results.Call, data []byte, start time.Time) {
	var v struct {
		Type    string `json:"type"`
		Model   string `json:"model"`
		Stop    string `json:"stop_reason"`
		Usage   *usage `json:"usage"`
		Message struct {
			Model string `json:"model"`
			Usage *usage `json:"usage"`
		} `json:"message"`
		Details details `json:"stop_details"`
		Delta   struct {
			Stop    string  `json:"stop_reason"`
			Details details `json:"stop_details"`
		} `json:"delta"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &v) != nil {
		return
	}
	if name := v.Model + v.Message.Model; name != "" {
		c.Served = name
	}
	if v.Type == "content_block_delta" && c.FirstMS == 0 {
		c.FirstMS = max(1, time.Since(start).Milliseconds())
	}
	if stop := v.Stop + v.Delta.Stop; stop != "" {
		c.Finish = stop
	}
	if c.Finish == Refused && m.category == "" {
		m.category = v.Details.Category + v.Delta.Details.Category
		c.Error = "refused: " + m.category
	}
	if v.Type == "error" {
		c.Error = v.Error.Type + ": " + v.Error.Message
	}
	for _, u := range []*usage{v.Message.Usage, v.Usage} {
		if u == nil {
			continue
		}
		for to, from := range map[*int64]*int64{&m.input: u.Input, &m.write: u.Write, &m.hour: u.Kept.Hour, &m.hit: u.Read, &m.wrote: u.Output} {
			if from != nil {
				*to = *from
			}
		}
		c.Reasoning = max(c.Reasoning, u.Detail.Thinking)
	}
	c.Prompt, c.Cached, c.Output = m.input+m.write+m.hit, m.hit, m.wrote
	c.USD = (float64(m.input)*m.price.Input + float64(m.write-m.hour)*m.price.CacheWrite + float64(m.hour)*m.price.CacheWriteHour + float64(m.hit)*m.price.CacheRead + float64(m.wrote)*m.price.Output) / 1e6
	switch m.category { // Not billed if nothing was written.
	case "cyber", "cryptanalysis", "general_harms":
		if c.Output == 0 {
			c.USD = 0
		}
	}
}
