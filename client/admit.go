package client

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"

	quotav1alpha1 "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
)

// Reason says why a decision is what it is.
type Reason string

// The reasons.
const (
	ReasonAdmitted    Reason = "admitted"    // work: the service admitted it
	ReasonFlagged     Reason = "flagged"     // work: the store did not answer in time and the Plan let it pass; alert
	ReasonExhausted   Reason = "exhausted"   // refuse: the customer's ceiling is reached
	ReasonUnavailable Reason = "unavailable" // refuse: the service answered, its store did not, and the Plan decided
	ReasonNoAnswer    Reason = "no_answer"   // work or refuse, by the meter's rule
	ReasonFault       Reason = "fault"       // refuse: something is wrong that a wait does not mend; alert
	ReasonBadID       Reason = "bad_id"      // refuse: the id that the customer sent is not one quota takes
	ReasonCancelled   Reason = "cancelled"   // in Event only: the caller's context ended, and Admit returned its error
)

// Decision is what the product does with one piece of work. The zero value refuses.
type Decision struct {
	Work   bool   // true: do the work; false: refuse it
	Reason Reason // why
	Alert  bool   // true: somebody has to look

	// Answer is the service's answer, or nil when it gave none: no answer, a bad id, or a fault of an error. An answer with an outcome
	// that the client does not know is a fault with the Answer set.
	Answer *quotav1alpha1.AdmitResponse

	Code         connect.Code // the code of the last error; 0 when the service answered
	ServerReason string       // the reason word of the last error, such as "keys" or "meter"; "" when there is none
	Tries        int          // the requests that were sent: 0, 1 or 2
}

// ErrNoRule is the error of [Client.Admit] for a meter that has no rule for "no answer" in the Config.
var ErrNoRule = errors.New("quota client: the meter has no rule for no answer")

// AdmitOption says something about one question.
type AdmitOption func(*question)

type question struct{ idFromCustomer bool }

// IDFromCustomer says that the request's id was made by the customer (or from what the customer sent). A refusal of the id is then
// the customer's fault and not a fault of the product.
func IDFromCustomer() AdmitOption { return func(q *question) { q.idFromCustomer = true } }

// Admit asks whether one piece of work may run, and returns within the Total time.
//
// req.Id is the id of the piece of work: the caller makes it once and keeps it for every repeat (docs/integrating.md). The client
// sends the same id on its own repeat.
//
// The error is not nil in two cases only, and the decision then refuses: the meter has no rule ([ErrNoRule]), or ctx ended. The
// caller's own cancel or deadline is the caller's, never "no answer": the work must not start then, whatever the meter's rule says.
// A try that ctx's deadline limited and that fails within 2 ms of it counts as ended by ctx too. A ctx with less than the Total time
// left still reaches the rule when the question is decided before it ends, such as when the connection is refused at once.
// Everything else, a fault included, is a decision.
func (c *Client) Admit(ctx context.Context, req *quotav1alpha1.AdmitRequest, opts ...AdmitOption) (Decision, error) {
	var q question
	for _, o := range opts {
		o(&q)
	}
	rule, ok := c.noAnswer[req.GetMeter()]
	if !ok {
		return Decision{}, ErrNoRule
	}
	start := time.Now()
	// A question that the caller ends is counted too, so that the counts add up to the questions asked.
	cancelled := func(tries int, alert bool, err error) (Decision, error) {
		if c.hooks.Decided != nil {
			c.hooks.Decided(context.WithoutCancel(ctx), Event{
				Meter: req.GetMeter(), Reason: ReasonCancelled, Alert: alert, Tries: tries, Elapsed: time.Since(start),
			})
		}
		return Decision{}, err
	}
	if err := ctx.Err(); err != nil {
		return cancelled(0, false, err)
	}
	total, cancel := context.WithTimeout(ctx, c.times.Total)
	defer cancel()

	d, err := c.ask(ctx, total, req, q)
	if err != nil {
		// A question that waited for an answer until the caller's deadline is one without an answer: it counts towards the alert of
		// a long spell, and still starts no work. A cancel says nothing about the service.
		unanswered := d.Tries > 0 && errors.Is(err, context.DeadlineExceeded) && d.Code != connect.CodeUnauthenticated
		return cancelled(d.Tries, unanswered && c.goneOnTooLong(true), err)
	}
	if d.Reason == ReasonNoAnswer {
		d.Work = rule == LetPass
	}
	if d.Tries > 0 && c.goneOnTooLong(d.Reason == ReasonNoAnswer) {
		d.Alert = true
	}
	if c.hooks.Decided != nil {
		c.hooks.Decided(ctx, Event{
			Meter: req.GetMeter(), Work: d.Work, Reason: d.Reason, Alert: d.Alert, Code: d.Code, ServerReason: d.ServerReason,
			Tries: d.Tries, Elapsed: time.Since(start),
		})
	}
	return d, nil
}

// goneOnTooLong records whether the last question had an answer, and reports whether "no answer" has gone on for longer than
// AlertAfter, over three questions or more.
func (c *Client) goneOnTooLong(without bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !without {
		c.noAnswers = 0
		return false
	}
	if c.noAnswers == 0 {
		c.noAnswerSince = time.Now()
	}
	c.noAnswers++
	return c.noAnswers >= alertQuestions && time.Since(c.noAnswerSince) > c.times.AlertAfter
}

// callerMargin is how near the caller's deadline a failed try, limited by that deadline, is taken as ended by it. The service is told
// the same deadline, and its deadline_exceeded can arrive a moment before the caller's clock says so.
const callerMargin = 2 * time.Millisecond

// ask runs the tries of one question: one, and at most one more. The second is the repeat after "no answer", while fewer than
// MaxRepeats of those are in flight; or after a refused token; or, outside that limit, after a call that the listener did not look
// at. The error is the caller's context; the decision then holds the tries and the last code only.
func (c *Client) ask(caller, total context.Context, req *quotav1alpha1.AdmitRequest, q question) (Decision, error) {
	var (
		d            Decision
		cn           = c.current()
		fresh        bool // read the token again
		refusedToken bool // a try of this question was unauthenticated
		probing      bool // the repeat is the probe for a token that stays refused, on a connection of its own
		keys         bool // a try of this question said that the service has no token keys

		// A try was not examined, or got no verdict on a connection that was refused: this try is the one that decides, and it
		// never ends at the rule without a verdict of its own.
		decides bool
		held    connect.Code // the refusal of the connection that was left
	)
	defer func() { c.release(cn) }()
	move := func(next *conn) {
		c.release(cn)
		cn = next
	}
	repeating := false // this question holds a place among the repeats in flight
	defer func() {
		if repeating {
			<-c.repeats
		}
	}()
	mayRepeat := func() bool {
		if d.Tries >= 2 {
			return false
		}
		select {
		case c.repeats <- struct{}{}:
			repeating = true
			return true
		default:
			return false
		}
	}
	done := func(reason Reason, alert bool) (Decision, error) {
		d.Reason, d.Alert = reason, alert || keys
		return d, nil
	}

	if !encodes(req) {
		d.Code = connect.CodeInternal
		return done(ReasonFault, true)
	}

	for {
		token, err := c.token(total, fresh)
		if cerr := caller.Err(); cerr != nil {
			return d, cerr
		}
		if err != nil {
			return done(ReasonFault, true)
		}

		limit := c.times.Total
		if d.Tries == 0 {
			limit = c.times.FirstTry
		}
		tryCtx, cancel := context.WithTimeout(total, limit)
		res, met, err := call(tryCtx, cn.admit, token, req)
		d.Tries++
		if err == nil {
			cancel()
			c.refusedAgain("") // the token is taken
			if probing {
				c.keep(cn)
			}
			d.Answer, d.Code, d.ServerReason = res, 0, ""
			d.Work, d.Reason, d.Alert = answered(res)
			d.Alert = d.Alert || keys
			return d, nil
		}
		if cerr := caller.Err(); cerr != nil {
			cancel()
			return d, cerr
		}
		what, code, reason := classify(tryCtx, err, met)
		// The service gives a reason with every unavailable of its own: without one, on a connection that was never accepted,
		// the call was not examined.
		if what == bare {
			what = notExamined
			if met.peers.accepted(met) {
				what = noAnswer
			}
		}
		// No verdict of its own: the service wrote no reason and no other code.
		silent := what == noAnswer && reason == ""
		var refusal connect.Code
		switch {
		case met.peers == nil:
		case what == notExamined:
			var noKeys bool
			refusal, noKeys = met.peers.held(total, met, tryCtx.Err() == nil)
			// The listener could not check the calls of this connection: that is no answer, as it is for the calls it did check.
			if noKeys && refusal == 0 {
				what, code, reason = noAnswer, connect.CodeUnavailable, reasonKeys
			}
		case silent:
			refusal, _ = met.peers.held(total, met, false)
		case what == noAnswer && reason == reasonKeys:
			refusal, _ = met.peers.held(total, met, tryCtx.Err() == nil)
		}
		// A known refusal wins over "keys": of this connection, or of the one that the question left.
		if what == noAnswer && reason == reasonKeys && (refusal != 0 || held != 0) {
			silent = true
		}
		deadline, has := caller.Deadline()
		limit2, _ := tryCtx.Deadline()
		cancel()
		d.Code, d.ServerReason = code, reason
		if has && !deadline.After(limit2) && time.Until(deadline) < callerMargin {
			return d, context.DeadlineExceeded
		}
		if cerr := caller.Err(); cerr != nil {
			return d, cerr
		}

		// A call that was not examined, and one without a verdict on a connection that was refused or after such a call: one
		// repeat on a new connection decides, and without a verdict there either it is a fault.
		if what == notExamined || silent && (decides || refusal != 0) {
			if !decides && d.Tries < 2 && total.Err() == nil {
				decides, held = true, refusal
				// For a refused token this repeat is also the one with the token read again.
				fresh = refusal == connect.CodeUnauthenticated
				move(c.replace(cn))
				continue
			}
			c.drop(cn)
			if held == 0 {
				held = refusal
			}
			if held != 0 {
				d.Code, d.ServerReason = held, "" // the refusal's verdict stands
				keys = false
			}
			if held == connect.CodeUnauthenticated {
				_, _ = c.token(total, true)
			}
			return done(ReasonFault, true)
		}

		switch what {
		case noAnswer:
			keys = keys || reason == reasonKeys
			if mayRepeat() {
				ready, cerr := wait(caller, total, c.pause())
				if cerr != nil {
					return d, cerr
				}
				if ready {
					move(c.fresh())
					fresh = false
					continue
				}
			}
			c.drop(cn)
			// A refused token stays refused: a repeat without an answer does not turn it into "no answer".
			if refusedToken {
				return done(ReasonFault, true)
			}
			return done(ReasonNoAnswer, false)
		case unauthenticated:
			refusedToken, fresh = true, true
			// Not under MaxRepeats: a change of the token refuses many at once, and each of them has to get through. On the kept
			// connection, unless no call on it was ever accepted: such a connection ends after 16 refusals.
			if d.Tries < 2 && total.Err() == nil {
				// A token that stays wrong is not tried twice by every question.
				again, probe := c.mayRepeatRefused(total)
				switch {
				case !again:
					return done(ReasonFault, true)
				case probe:
					// On a connection of its own, which may reach another copy: this one may refuse tokens that are good. The kept
					// one stays for the calls that it still takes, until the probe is answered.
					move(c.apart())
					probing = true
				case !met.peers.accepted(met):
					move(c.replace(cn))
				}
				continue
			}
			// No repeat is left. The token is still read again, for the next question.
			if d.Tries >= 2 {
				c.refusedAgain(token)
			}
			_, _ = c.token(total, true)
			return done(ReasonFault, true)
		default:
			if code == connect.CodeInvalidArgument && q.idFromCustomer && (reason == reasonID || reason == reasonIDTime) {
				return done(ReasonBadID, false)
			}
			return done(ReasonFault, true)
		}
	}
}

// probeEvery is how often a question repeats with a token that a repeat was refused with.
const probeEvery = time.Second

// refusedAgain records the token that a repeat was refused with; "" forgets it.
func (c *Client) refusedAgain(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stale, c.probed = token, time.Now()
}

// mayRepeatRefused reports whether a question whose token was refused tries again, and whether that try is the probe. Once a repeat
// was refused too, one question each second probes, and every other one ends after its first try, so that a token that stays wrong
// does not double the load and cost a handshake each time. A source that gives another token ends this at once.
func (c *Client) mayRepeatRefused(ctx context.Context) (again, probe bool) {
	c.mu.Lock()
	stale := c.stale
	c.mu.Unlock()
	if stale == "" {
		return true, false
	}
	now, err := c.token(ctx, true)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil && now != c.stale {
		c.stale = ""
	}
	if c.stale == "" {
		return true, false
	}
	if time.Since(c.probed) < probeEvery {
		return false, false
	}
	c.probed = time.Now()
	return true, true
}

// answered reads the service's answer. An outcome that the client does not know is a fault.
func answered(res *quotav1alpha1.AdmitResponse) (work bool, reason Reason, alert bool) {
	switch res.GetOutcome() {
	case quotav1alpha1.Outcome_OUTCOME_ADMITTED:
		if res.GetFlagged() {
			return true, ReasonFlagged, true
		}
		return true, ReasonAdmitted, false
	case quotav1alpha1.Outcome_OUTCOME_EXHAUSTED:
		return false, ReasonExhausted, false
	case quotav1alpha1.Outcome_OUTCOME_UNAVAILABLE:
		return false, ReasonUnavailable, false
	default:
		return false, ReasonFault, true
	}
}

// wait pauses before the repeat. It reports false when the question's time is over, and the caller's error when the caller's is.
func wait(caller, total context.Context, d time.Duration) (bool, error) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-total.Done():
	}
	if err := caller.Err(); err != nil {
		return false, err
	}
	return total.Err() == nil, nil
}
