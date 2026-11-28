package automation

import (
	"encoding/json"
	"fmt"

	"aquarea-control/internal/device"
)

// errorCond is true while the heat pump's last error (register 24, what the
// dashboard shows as "Last error"; it stays after the fault is gone) or
// current error (register 20, only while the fault is active) is the given
// code from the service manual's table. The condition always says which.
type errorCond struct {
	raw     int
	current bool
}

func parseError(raw json.RawMessage) (Expr, error) {
	var v struct {
		Code  string `json:"code"`
		Which string `json:"which"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	e, ok := device.ErrorByCode(v.Code)
	if !ok {
		return nil, fmt.Errorf("error: unknown code %q (use a code from the service manual, such as H76)", v.Code)
	}
	if e.Raw == 0 {
		return nil, fmt.Errorf("error: %s cannot be recognised yet (its number on the bus is not known)", e.Code)
	}
	if v.Which != "last" && v.Which != "current" {
		return nil, fmt.Errorf("error: say which error to check: last or current")
	}
	return errorCond{raw: e.Raw, current: v.Which == "current"}, nil
}

func (c errorCond) Eval(s Snapshot) Tri {
	code := s.LastErrorCode
	if c.current {
		code = s.ErrorCode
	}
	if code == nil {
		return Unknown
	}
	return tri(*code == c.raw)
}

// resetErrorParam is the "parameter" of the reset error action: nothing to
// put back, so it is allowed only in one-shot tasks.
const resetErrorParam = "reset_error"

// HasResetError reports whether the actions include "reset error".
func HasResetError(as []Action) bool {
	for _, a := range as {
		if a.Param() == resetErrorParam {
			return true
		}
	}
	return false
}

func init() {
	RegisterCondition("error", parseError)
	RegisterAction("reset_error", func(json.RawMessage) (Action, error) { return paramAction{resetErrorParam, ""}, nil })
}
