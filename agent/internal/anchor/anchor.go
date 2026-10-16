// Package anchor sends the audit chain head to the off-machine anchor API
// (specs/14), where it is stored under S3 Object Lock. If the local audit log
// is later rewritten, the anchored (seq, hash) pairs no longer match it.
package anchor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/sp33c/termctl-agent/internal/audit"
	"github.com/sp33c/termctl-agent/internal/hostkey"
)

// Record is one anchored chain head.
type Record struct {
	HostID string `json:"hostId"`
	Seq    uint64 `json:"seq"`
	Hash   string `json:"hash"`
	TS     string `json:"ts"`
	PubKey string `json:"pubkey"`
	Sig    string `json:"sig"`
}

// Anchorer pushes chain heads.
type Anchorer struct {
	URL     func() string // anchor API base URL; "" = off
	HostID  string
	HostKey string // relay host key (authenticates to the API)
	Sign    *hostkey.Key
	Log     *audit.Log
	State   string // anchor-state.json
	Client  *http.Client

	mu      sync.Mutex
	lastSeq uint64
	kick    chan struct{}
}

// New prepares an anchorer and loads the last anchored seq.
func New(url func() string, hostID, hostKey string, sign *hostkey.Key, log *audit.Log, state string) *Anchorer {
	a := &Anchorer{URL: url, HostID: hostID, HostKey: hostKey, Sign: sign, Log: log, State: state,
		Client: &http.Client{Timeout: 20 * time.Second}, kick: make(chan struct{}, 1)}
	if b, err := os.ReadFile(state); err == nil {
		var st struct {
			LastSeq uint64 `json:"lastSeq"`
		}
		if json.Unmarshal(b, &st) == nil {
			a.lastSeq = st.LastSeq
		}
	}
	return a
}

// Kick requests an anchor push soon (e.g. after a session ended).
func (a *Anchorer) Kick() {
	select {
	case a.kick <- struct{}{}:
	default:
	}
}

// Run pushes every interval and on Kick until ctx is done.
func (a *Anchorer) Run(ctx context.Context, interval func() time.Duration) {
	for {
		if err := a.Push(ctx); err != nil {
			a.Log.Must(audit.Event{Type: "anchor_fail", Role: "system", Actor: "agent",
				Data: map[string]string{"error": err.Error()}})
		}
		select {
		case <-ctx.Done():
			return
		case <-a.kick:
		case <-time.After(interval()):
		}
	}
}

func (a *Anchorer) auth() string { return "Termctl " + a.HostID + ":" + a.HostKey }

// Push anchors the current head if it moved since the last push.
func (a *Anchorer) Push(ctx context.Context) error {
	base := a.URL()
	if base == "" {
		return nil
	}
	seq, hash := a.Log.Head()
	a.mu.Lock()
	last := a.lastSeq
	a.mu.Unlock()
	if seq == 0 || seq <= last {
		return nil
	}
	ts := time.Now().UTC().Format(time.RFC3339)
	rec := Record{HostID: a.HostID, Seq: seq, Hash: hash, TS: ts, PubKey: a.Sign.PublicKey(),
		Sig: a.Sign.Sign(hostkey.AnchorMessage(a.HostID, seq, hash, ts))}
	body, _ := json.Marshal(rec)
	req, err := http.NewRequestWithContext(ctx, "POST", base+"/v1/anchors", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", a.auth())
	resp, err := a.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	switch resp.StatusCode {
	case 201, 200:
	case 409:
		return fmt.Errorf("anchor conflict at seq %d: the anchored hash differs from the local log (%s)", seq, bytes.TrimSpace(msg))
	default:
		return fmt.Errorf("anchor API: %s: %s", resp.Status, bytes.TrimSpace(msg))
	}
	a.mu.Lock()
	a.lastSeq = seq
	a.mu.Unlock()
	b, _ := json.Marshal(map[string]uint64{"lastSeq": seq})
	return os.WriteFile(a.State, b, 0o600)
}

// Fetch lists anchors after seq (ascending), following pages.
func (a *Anchorer) Fetch(ctx context.Context, after uint64) ([]Record, error) {
	var all []Record
	for {
		u := fmt.Sprintf("%s/v1/anchors/%s?after=%d&limit=500", a.URL(), a.HostID, after)
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", a.auth())
		resp, err := a.Client.Do(req)
		if err != nil {
			return nil, err
		}
		var page []Record
		if resp.StatusCode != 200 {
			msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
			resp.Body.Close()
			return nil, fmt.Errorf("anchor API: %s: %s", resp.Status, bytes.TrimSpace(msg))
		}
		err = json.NewDecoder(resp.Body).Decode(&page)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < 500 {
			return all, nil
		}
		after = page[len(page)-1].Seq
	}
}

// RemoteResult compares anchored heads with the local chain.
type RemoteResult struct {
	OK       bool   `json:"ok"`
	Anchors  int    `json:"anchors"`
	Matched  int    `json:"matched"`
	Missing  int    `json:"missing"` // anchored seq no longer in the local log (pruned or deleted)
	Mismatch string `json:"mismatch,omitempty"`
	LastSeq  uint64 `json:"lastAnchoredSeq"`
	Problem  string `json:"problem,omitempty"`
}

// VerifyRemote fetches every anchor and checks each anchored (seq, hash)
// against the local audit files in dir.
func (a *Anchorer) VerifyRemote(ctx context.Context, dir string) (RemoteResult, error) {
	recs, err := a.Fetch(ctx, 0)
	if err != nil {
		return RemoteResult{}, err
	}
	local, err := audit.Hashes(dir)
	if err != nil {
		return RemoteResult{}, err
	}
	res := RemoteResult{OK: true, Anchors: len(recs)}
	for _, r := range recs {
		res.LastSeq = r.Seq
		h, ok := local[r.Seq]
		switch {
		case !ok:
			res.Missing++
		case h != r.Hash:
			res.OK = false
			res.Mismatch = "seq " + strconv.FormatUint(r.Seq, 10)
			res.Problem = "local entry differs from the anchored hash: the log was rewritten after anchoring"
			return res, nil
		default:
			res.Matched++
		}
	}
	return res, nil
}
