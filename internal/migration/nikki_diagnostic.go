package migration

import "errors"

// Raw parser errors can contain credentials. Expose only fixed categories,
// rule positions and a value-free description of unsupported group options.
type routeIssue struct {
	category string
	index    int
	total    int
	fallback *FallbackInfo
	builtin  *BuiltinGroupInfo
}

func (e *routeIssue) Error() string { return ErrNikkiRules104.Error() }
func (e *routeIssue) Unwrap() error { return ErrNikkiRules104 }

func routeFailure(category string, index, total int) error {
	return &routeIssue{category: category, index: index, total: total}
}

func NikkiRouteDiagnostic(err error) (category string, index, total int) {
	var detail *routeIssue
	if !errors.As(err, &detail) || detail == nil {
		return "", 0, 0
	}
	return detail.category, detail.index, detail.total
}

func routeConversionError(err error, total int) error {
	var rule *NikkiRuleError
	if !errors.As(err, &rule) {
		return routeFailure("profile_validation", 0, total)
	}
	category := "invalid_rule"
	switch rule.Reason {
	case "expected final MATCH", "missing final MATCH":
		category = "terminal_match"
	case "unsupported condition":
		category = "unsupported_condition"
	case "invalid position or unsupported modifier":
		category = "modifier_or_position"
	case "unsupported policy", "target":
		category = "unsupported_target"
	case "process", "invalid address family or prefix", "unsupported category selector":
		category = "invalid_operand"
	}
	return routeFailure(category, rule.Index, total)
}
