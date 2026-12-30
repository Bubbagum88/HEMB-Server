package ha

import (
	"context"
	"strings"
	"time"
)

// NewPlayerWait is how long AddPlayer waits for a newly added device's media player to appear. Home Assistant
// makes it once it has connected to the device, usually within a few seconds.
var NewPlayerWait = 15 * time.Second

// newPlayerPoll is the time between looks at the entity registry while waiting.
var newPlayerPoll = time.Second

// AddPlayer presses Configure on a discovered speaker's or TV's card (FinishDiscovered) and shares the media
// players that came of it with Assist, so voice can use the device. Only new players are shared: one that was
// there before keeps the choice the person made on Home Assistant's Expose page. It answers what to tell the
// person; an error means the device wasn't added. Adding worked and sharing didn't: that's said, not an error.
func (c *Client) AddPlayer(ctx context.Context, flowID, domain string) (string, error) {
	ws, err := c.Dial(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = ws.Close() }() // everything was answered already
	old, err := ws.IntegrationEntities(ctx, domain, "media_player")
	if err != nil {
		return "", err
	}
	msg, err := c.FinishDiscovered(ctx, flowID, domain)
	if err != nil {
		return "", err
	}
	made, err := ws.newPlayers(ctx, domain, old)
	if err == nil && len(made) == 0 {
		return msg + "; its player hasn't appeared yet (is the device on?)", nil
	}
	if err == nil {
		_, err = ws.EnsureExposed(ctx, Assist, made)
	}
	if err != nil {
		return msg + "; sharing it with the voice assistant failed: " + err.Error(), nil
	}
	return msg + ", shared with the voice assistant as " + strings.Join(made, ", "), nil
}

// newPlayers waits for media players of an integration that aren't in old. One card can add several (Google
// Cast), so once there is one it keeps looking until a look finds no more.
func (ws *WS) newPlayers(ctx context.Context, domain string, old []string) ([]string, error) {
	had := map[string]bool{}
	for _, id := range old {
		had[id] = true
	}
	deadline := time.Now().Add(NewPlayerWait)
	var made []string
	for {
		now, err := ws.IntegrationEntities(ctx, domain, "media_player")
		if err != nil {
			return nil, err
		}
		var fresh []string
		for _, id := range now {
			if !had[id] {
				fresh = append(fresh, id)
			}
		}
		if settled := len(fresh) > 0 && len(fresh) == len(made); settled || !time.Now().Before(deadline) {
			return fresh, nil
		}
		made = fresh
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(newPlayerPoll):
		}
	}
}
