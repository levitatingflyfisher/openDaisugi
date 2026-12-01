package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/opendaisugi/coppice/internal/cockpit"
	"github.com/opendaisugi/coppice/internal/willow"
)

// newWillowResponder builds the default live Willow room responder for
// `coppice web`, `coppice web serve`, and `coppice server` AutoStart.
// It is off unless COPPICE_WILLOW_AUTO_RESPOND=1 (or true/on/yes): a reply runs
// an agent on room text, and a synced room carries text from remote peers.
func (c *CLI) newWillowResponder() *willow.Responder {
	rawToggle := strings.ToLower(strings.TrimSpace(os.Getenv("COPPICE_WILLOW_AUTO_RESPOND")))
	if rawToggle != "1" && rawToggle != "true" && rawToggle != "on" && rawToggle != "yes" {
		return nil
	}

	author := strings.TrimSpace(os.Getenv("COPPICE_WILLOW_AUTHOR"))
	if author == "" {
		author = "steward"
	}
	policy := willow.NormalizeReplyPolicy(os.Getenv("COPPICE_WILLOW_POLICY"))
	backend := cockpit.NormalizeStewardBackend(os.Getenv("COPPICE_WILLOW_BACKEND"))
	if backend == "" {
		backend = "auto"
	}

	runner := cockpit.NewExecStewardRunner()
	return willow.NewResponder(willow.ResponderConfig{
		Author:        author,
		Aliases:       []string{"steward", "agent", "bot", "daisugi"},
		Policy:        policy,
		Timeout:       90 * time.Second,
		MaxConcurrent: 2,
		Reply: func(ctx context.Context, req willow.ReplyRequest) (willow.ReplyResponse, error) {
			sysCtx := buildWillowStewardContext(req)
			msgText := strings.TrimSpace(fmt.Sprint(req.Event.Payload["text"]))
			attachments := willow.EventAttachments(req.Event)
			res, err := runner.Run(ctx, cockpit.StewardRunRequest{
				Message:     msgText,
				Backend:     backend,
				Context:     sysCtx,
				Attachments: attachments,
			}, nil)
			if err != nil {
				return willow.ReplyResponse{}, err
			}
			return willow.ReplyResponse{
				Text:  res.Reply,
				Model: res.Model,
			}, nil
		},
		OnError: func(roomName string, ev willow.RoomEvent, err error) {
			if c != nil && c.Err != nil {
				fmt.Fprintf(c.Err, "willow responder (%s, %s): %v\n", roomName, ev.EventID, err)
			}
		},
	})
}

func buildWillowStewardContext(req willow.ReplyRequest) string {
	var b strings.Builder
	b.WriteString("You are the Floor Steward participating in a shared Willow CRDT room.\n")
	b.WriteString("Reply directly and concisely to the latest human message below.\n")
	b.WriteString("End your response with <summary>one-line takeaway under 240 chars</summary>.\n\n")
	b.WriteString("Room: ")
	b.WriteString(req.RoomID)
	b.WriteString("\nTriggering author: ")
	b.WriteString(req.Event.Author)
	if atts := willow.EventAttachments(req.Event); len(atts) > 0 {
		b.WriteString("\nAttached media handles: ")
		b.WriteString(strings.Join(atts, ", "))
	}
	b.WriteString("\n\nRecent Room View:\n")
	b.WriteString(req.ViewMarkdown)
	return b.String()
}
