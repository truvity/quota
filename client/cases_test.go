package client_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/truvity/quota/client"
	quotav1alpha1 "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
)

type caseFile struct {
	Times struct {
		TotalMs       int `json:"totalMs"`
		FirstTryMs    int `json:"firstTryMs"`
		PauseMs       int `json:"pauseMs"`
		PauseJitterMs int `json:"pauseJitterMs"`
		AlertAfterMs  int `json:"alertAfterMs"`
	} `json:"times"`
	Cases []struct {
		Name         string `json:"name"`
		Description  string `json:"description"`
		Rule         string `json:"rule"`
		AlertAfterMs int    `json:"alertAfterMs"`
		MaxRepeats   int    `json:"maxRepeats"`
		Token        string `json:"token"`
		Steps        []step `json:"steps"`
	} `json:"cases"`
}

type step struct {
	WaitMs         int         `json:"waitMs"`
	IDFromCustomer bool        `json:"idFromCustomer"`
	CancelAfterMs  int         `json:"cancelAfterMs"`
	DeadlineMs     int         `json:"deadlineMs"`
	Meter          string      `json:"meter"`
	AtOnce         int         `json:"atOnce"`
	Server         []behaviour `json:"server"`
	Expect         struct {
		Work             bool     `json:"work"`
		Reason           string   `json:"reason"`
		Alert            bool     `json:"alert"`
		Tries            int      `json:"tries"`
		Code             string   `json:"code"`
		Cancelled        bool     `json:"cancelled"`
		DeadlineExceeded bool     `json:"deadlineExceeded"`
		NoRule           bool     `json:"noRule"`
		MaxMs            int      `json:"maxMs"`
		FreshToken       bool     `json:"freshToken"`
		Connections      []string `json:"connections"`
	} `json:"expect"`
}

func ms(n int) time.Duration { return time.Duration(n) * time.Millisecond }

// slowSource answers after longer than any question of the cases may take.
type slowSource struct{ released <-chan struct{} }

func (s slowSource) Token(context.Context, bool) (string, error) {
	<-s.released
	return "secret-token-late", nil
}

// caseTokens is the token source that a case asks for.
func caseTokens(t *testing.T, kind string) client.TokenSource {
	switch kind {
	case "":
		return &counting{}
	case "fixed":
		return brokenToken{value: "secret-token-fixed"}
	case "unusable":
		return brokenToken{value: "two words"}
	case "slow":
		released := make(chan struct{})
		t.Cleanup(func() { close(released) })
		return slowSource{released}
	}
	t.Fatalf("token: %q", kind)
	return nil
}

// TestCases runs testdata/cases.json: every row of record 0011's table, and what follows from it.
func TestCases(t *testing.T) {
	raw, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var file caseFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields() // a misspelt field would otherwise be a case that checks less than it says
	if err := dec.Decode(&file); err != nil {
		t.Fatal(err)
	}
	if len(file.Cases) == 0 {
		t.Fatal("no cases")
	}

	for _, tc := range file.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			rules := map[string]client.Rule{"refuse": client.Refuse, "letPass": client.LetPass}
			s := newServer(t)
			times := client.Times{
				Total: ms(file.Times.TotalMs), FirstTry: ms(file.Times.FirstTryMs), Pause: ms(file.Times.PauseMs),
				PauseJitter: ms(file.Times.PauseJitterMs), AlertAfter: ms(file.Times.AlertAfterMs),
			}
			if tc.AlertAfterMs != 0 {
				times.AlertAfter = ms(tc.AlertAfterMs)
			}
			var mu sync.Mutex
			var hooked []string
			c := newClient(t, s, rules[tc.Rule], func(cfg *client.Config) {
				cfg.Times, cfg.MaxRepeats, cfg.Tokens = times, tc.MaxRepeats, caseTokens(t, tc.Token)
				cfg.Hooks.Decided = func(_ context.Context, e client.Event) {
					mu.Lock()
					defer mu.Unlock()
					hooked = append(hooked, fmt.Sprintf("%+v", e))
				}
			})

			conns := map[string]bool{}
			last := ""
			for i, st := range tc.Steps {
				time.Sleep(ms(st.WaitMs))
				before := len(s.requests())
				s.play(st.Server...)
				atOnce := max(st.AtOnce, 1)
				var (
					ids       = make([]string, atOnce)
					decisions = make([]client.Decision, atOnce)
					errs      = make([]error, atOnce)
					wg        sync.WaitGroup
				)
				hooks := len(hooked)
				start := time.Now()
				for n := range atOnce {
					ids[n] = fmt.Sprintf("019b7c1e-0000-7000-8%03d-%012d", n, i)
					wg.Go(func() {
						ctx, cancel := context.WithCancel(context.Background())
						defer cancel()
						if st.CancelAfterMs != 0 {
							time.AfterFunc(ms(st.CancelAfterMs), cancel)
						}
						if st.DeadlineMs != 0 {
							var stop context.CancelFunc
							ctx, stop = context.WithTimeout(ctx, ms(st.DeadlineMs))
							defer stop()
						}
						var opts []client.AdmitOption
						if st.IDFromCustomer {
							opts = append(opts, client.IDFromCustomer())
						}
						req := admitRequest(ids[n])
						if st.Meter != "" {
							req.Meter = st.Meter
						}
						decisions[n], errs[n] = c.Admit(ctx, req, opts...)
					})
				}
				wg.Wait()
				took := time.Since(start)

				want := st.Expect
				got := s.requests()[before:]
				if len(got) != want.Tries {
					t.Fatalf("step %d: the server got %d requests, want %d (%+v, %v)", i, len(got), want.Tries, decisions, errs)
				}
				if want.MaxMs != 0 && took > ms(want.MaxMs) {
					t.Errorf("step %d: took %v, want at most %v", i, took, ms(want.MaxMs))
				}
				wantHooks := atOnce
				if want.NoRule {
					wantHooks = 0
				}
				if len(hooked)-hooks != wantHooks {
					t.Errorf("step %d: the hook ran %d times, want %d", i, len(hooked)-hooks, wantHooks)
				}
				for n, d := range decisions {
					err := errs[n]
					if d.Work != want.Work {
						t.Errorf("step %d: work = %v, want %v (%+v)", i, d.Work, want.Work, d)
					}
					switch {
					case want.NoRule:
						if !errors.Is(err, client.ErrNoRule) {
							t.Errorf("step %d: err = %v, want no rule", i, err)
						}
					case want.Cancelled || want.DeadlineExceeded:
						wantErr := context.Canceled
						if want.DeadlineExceeded {
							wantErr = context.DeadlineExceeded
						}
						counted := len(hooked) > hooks && strings.Contains(hooked[hooks], "Reason:cancelled") &&
							strings.Contains(hooked[hooks], fmt.Sprintf("Alert:%v ", want.Alert)) &&
							strings.Contains(hooked[hooks], fmt.Sprintf("Tries:%d ", want.Tries))
						if !errors.Is(err, wantErr) || !counted {
							t.Errorf("step %d: err = %v, hooked %v: want %v, counted once as cancelled", i, err, hooked[hooks:], wantErr)
						}
					default:
						if err != nil {
							t.Fatalf("step %d: %v", i, err)
						}
						// Of questions at once, each has tries of its own; their sum is checked above.
						if string(d.Reason) != want.Reason || d.Alert != want.Alert || atOnce == 1 && d.Tries != want.Tries {
							t.Errorf("step %d: reason %q alert %v tries %d, want %q %v %d (%+v)",
								i, d.Reason, d.Alert, d.Tries, want.Reason, want.Alert, want.Tries, d)
						}
						if want.Code != "" && d.Code.String() != want.Code {
							t.Errorf("step %d: code %v, want %s", i, d.Code, want.Code)
						}
					}
				}

				for n, q := range got {
					var req quotav1alpha1.AdmitRequest
					if err := proto.Unmarshal(q.body, &req); err != nil || atOnce == 1 && req.GetId() != ids[0] {
						t.Errorf("step %d try %d: the request's id is not the question's (%v)", i, n, err)
					}
					if q.path != "/quota.v1alpha1.QuotaService/Admit" || !strings.HasPrefix(q.token, "secret-token-") || q.proto != 2 {
						t.Errorf("step %d try %d: path %q, HTTP/%d, or no bearer token", i, n, q.path, q.proto)
					}
					if n < len(want.Connections) {
						switch want.Connections[n] {
						case "new":
							if conns[q.remote] {
								t.Errorf("step %d try %d: on a connection that was used before, want a new one", i, n)
							}
						case "kept":
							if q.remote != last {
								t.Errorf("step %d try %d: on another connection than the request before, want the kept one", i, n)
							}
						default:
							t.Fatalf("connections: %q", want.Connections[n])
						}
					}
					conns[q.remote], last = true, q.remote
				}
				if want.FreshToken && (len(got) != 2 || got[0].token == got[1].token) {
					t.Errorf("step %d: the repeat did not carry a token read again", i)
				}

				texts := append([]string{fmt.Sprint(errs), fmt.Sprintf("%s %s", decisions[0].Reason, decisions[0].ServerReason)}, hooked...)
				for _, text := range texts {
					for _, secret := range []string{ids[0], "customer-sample-1", "secret-token"} {
						if strings.Contains(text, secret) {
							t.Errorf("step %d: an error or hook text holds %q: %s", i, secret, text)
						}
					}
				}
			}
		})
	}
}
