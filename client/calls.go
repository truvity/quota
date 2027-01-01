package client

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"

	quotav1alpha1 "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
)

// The plain calls: one request with the sign-in, under the caller's context, and no repeat. A context without a deadline gets the
// Plain time, 2 seconds by default, and no call takes longer than PlainMax, 30 seconds by default. A caller that gets no answer to a
// write does not know whether it was done; record 0011 says how the writer of limits repeats.
//
// The error is the caller's context error, or a *connect.Error with the service's code and a message that holds the call and the
// reason word only.

// SetLimit sets a customer's own ceiling for a meter.
func (c *Client) SetLimit(ctx context.Context, req *quotav1alpha1.SetLimitRequest) (*quotav1alpha1.SetLimitResponse, error) {
	return plain(ctx, c, "SetLimit", func(cn *conn) *connect.Client[quotav1alpha1.SetLimitRequest, quotav1alpha1.SetLimitResponse] {
		return cn.set
	}, req)
}

// GetLimit reads a customer's stored ceiling for a meter.
func (c *Client) GetLimit(ctx context.Context, req *quotav1alpha1.GetLimitRequest) (*quotav1alpha1.GetLimitResponse, error) {
	return plain(ctx, c, "GetLimit", func(cn *conn) *connect.Client[quotav1alpha1.GetLimitRequest, quotav1alpha1.GetLimitResponse] {
		return cn.get
	}, req)
}

// DeleteLimit removes a customer's stored ceiling for a meter.
func (c *Client) DeleteLimit(ctx context.Context, req *quotav1alpha1.DeleteLimitRequest) (*quotav1alpha1.DeleteLimitResponse, error) {
	return plain(ctx, c, "DeleteLimit", func(cn *conn) *connect.Client[quotav1alpha1.DeleteLimitRequest, quotav1alpha1.DeleteLimitResponse] {
		return cn.delete
	}, req)
}

// Usage reads the standing of a customer's meters.
func (c *Client) Usage(ctx context.Context, req *quotav1alpha1.UsageRequest) (*quotav1alpha1.UsageResponse, error) {
	return plain(ctx, c, "Usage", func(cn *conn) *connect.Client[quotav1alpha1.UsageRequest, quotav1alpha1.UsageResponse] {
		return cn.usage
	}, req)
}

func plain[Req, Res any](ctx context.Context, c *Client, name string, of func(*conn) *connect.Client[Req, Res], req *Req) (*Res, error) {
	start := time.Now()
	cn := c.current()
	defer c.release(cn)

	longest := c.times.PlainMax
	if _, ok := ctx.Deadline(); !ok {
		longest = min(c.times.Plain, longest)
	}
	limited, cancel := context.WithTimeout(ctx, longest)
	defer cancel()

	var (
		res    *Res
		code   connect.Code
		reason string
		err    error
	)
	token, terr := c.token(limited, false)
	if !encodes(req) {
		code, err = connect.CodeInternal, errNotEncoded
	} else if terr != nil {
		// As for a refused token: the call cannot be made.
		code, err = connect.CodeUnauthenticated, terr
	} else {
		var met *observed
		if res, met, err = call(limited, of(cn), token, req); err != nil {
			var what kind
			what, code, reason = classify(limited, err, met)
			switch what {
			case noAnswer, notExamined, bare:
				c.drop(cn)
			case unauthenticated:
				_, _ = c.token(limited, true) // read again for the next call; this one is not repeated
			}
		}
	}
	if c.hooks.Called != nil {
		c.hooks.Called(ctx, CallEvent{Call: name, Code: code, ServerReason: reason, Elapsed: time.Since(start)})
	}
	if err == nil {
		return res, nil
	}
	if cerr := ctx.Err(); cerr != nil {
		return nil, cerr
	}
	word := reason
	if word == "" {
		word = code.String()
	}
	return nil, connect.NewError(code, errors.New("quota client: "+name+": "+word))
}
