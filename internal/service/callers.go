package service

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"atoom.id/socket"

	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
)

// The rights of a caller. They are given apart (docs/decisions/0011, "Who may call").
const (
	rightSpend  = 1 << iota // Admit, Usage, GetLimit
	rightLimits             // SetLimit, DeleteLimit, GetLimit, Usage
)

// procedureRights holds, for each procedure, the rights of which any one admits it. A procedure that is not here is in no right and is
// refused for everybody, so that a call added to the contract is closed until it is listed.
var procedureRights = map[string]int{
	quotav1alpha1connect.QuotaServiceAdmitProcedure:       rightSpend,
	quotav1alpha1connect.QuotaServiceUsageProcedure:       rightSpend | rightLimits,
	quotav1alpha1connect.QuotaServiceGetLimitProcedure:    rightSpend | rightLimits,
	quotav1alpha1connect.QuotaServiceSetLimitProcedure:    rightLimits,
	quotav1alpha1connect.QuotaServiceDeleteLimitProcedure: rightLimits,
}

// The reasons of the refusals of the guard, beside atoom's socket.ReasonCaller for a caller that is not listed.
const (
	reasonRight     = "right"     // the caller is listed, without a right that holds the procedure
	reasonProcedure = "procedure" // the procedure is in no right
)

var (
	namespaceRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	accountRE   = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
)

const maxAccountName = 253

// callers is a repeatable --caller: the rights of each ServiceAccount, keyed by "sa:<namespace>/<name>" (socket.Workload.String).
type callers map[string]int

// String implements flag.Value.
func (c callers) String() string {
	names := make([]string, 0, len(c))
	for n := range c {
		names = append(names, n)
	}
	slices.Sort(names)
	return strings.Join(names, ",")
}

// Set implements flag.Value. The form is exact: sa:<namespace>/<name>=spend, =limits or =spend,limits. There is no wildcard, no default
// ServiceAccount and no caller twice.
func (c callers) Set(s string) error {
	account, rights, ok := strings.Cut(s, "=")
	if !ok {
		return errors.New("the form is sa:<namespace>/<name>=spend|limits|spend,limits")
	}
	rest, ok := strings.CutPrefix(account, "sa:")
	if !ok {
		return errors.New(`a caller is "sa:<namespace>/<name>"`)
	}
	namespace, name, ok := strings.Cut(rest, "/")
	if !ok || !namespaceRE.MatchString(namespace) {
		return errors.New("the namespace is not a Kubernetes namespace name")
	}
	if len(name) > maxAccountName || !accountRE.MatchString(name) {
		return errors.New("the name is not a Kubernetes ServiceAccount name")
	}
	if name == "default" {
		return errors.New(`the "default" ServiceAccount is not a caller: give the program an account of its own`)
	}
	var mask int
	switch rights {
	case "spend":
		mask = rightSpend
	case "limits":
		mask = rightLimits
	case "spend,limits":
		mask = rightSpend | rightLimits
	default:
		return errors.New("the rights are spend, limits or spend,limits")
	}
	if _, dup := c[account]; dup {
		return fmt.Errorf("the caller %s is listed twice", account)
	}
	c[account] = mask
	return nil
}

// allow is the guard of the listener.
func (c callers) allow() socket.Allow { return socket.AllowCaller(c.refuse) }

// refuse is the rule of the guard: "" admits, anything else is the reason of the refusal.
func (c callers) refuse(who socket.Caller, procedure string) string {
	if who.Kind != socket.CallerWorkload || who.Workload.Host != "" {
		return socket.ReasonCaller
	}
	have, ok := c[who.Workload.String()]
	if !ok {
		return socket.ReasonCaller
	}
	need, ok := procedureRights[procedure]
	if !ok {
		return reasonProcedure
	}
	if have&need == 0 {
		return reasonRight
	}
	return ""
}
