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

	// Answer is the service's answer, or nil when it gave none (no answer, a fault, a bad id).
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
// So a ctx with less than the Total time left never reaches the rule. Everything else, a fault included, is a decision.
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
	cancelled := func(tries int, err error) (Decision, error) {
		if c.hooks.Decided != nil {
			c.hooks.Decided(context.WithoutCancel(ctx), Event{
				Meter: req.GetMeter(), Reason: ReasonCancelled, Tries: tries, Elapsed: time.Since(start),
			})
		}
		return Decision{}, err
	}
	if err := ctx.Err(); err != nil {
		return cancelled(0, err)
	}
	total, cancel := context.WithTimeout(ctx, c.times.Total)
	defer cancel()

	d, err := c.ask(ctx, total, req, q)
	if err != nil {
		return cancelled(d.Tries, err)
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

// ask runs the tries of one question: one, and at most one more, after "no answer" or after a refused token, while fewer than
// MaxRepeats repeats after no answer are in flight. The error is the caller's context; the decision then holds the tries only.
func (c *Client) ask(caller, total context.Context, req *quotav1alpha1.AdmitRequest, q question) (Decision, error) {
	var (
		d            Decision
		cn           = c.current()
		fresh        bool // read the token again
		refusedToken bool // a try of this question was unauthenticated
		keys         bool // a try of this question said that the service has no token keys
	)
	defer func() { c.release(cn) }()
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
		cancel()
		d.Code, d.ServerReason = code, reason

		switch what {
		case noAnswer:
			keys = keys || reason == reasonKeys
			if mayRepeat() {
				ready, cerr := wait(caller, total, c.pause())
				if cerr != nil {
					return d, cerr
				}
				if ready {
					cn = c.fresh()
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
			// On the kept connection, and not under MaxRepeats: a change of the token refuses many at once, and each of them
			// has to get through.
			if d.Tries < 2 && total.Err() == nil {
				continue
			}
			// No repeat is left. The token is still read again, for the next question.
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
