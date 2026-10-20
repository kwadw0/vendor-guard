package form_submissions

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"preuvio/internal/repo"

	"github.com/go-playground/validator/v10"
)

// FieldValidationError describes a single rejected answer, keyed by the
// field's background key (fld_xxx) so the frontend can highlight it.
type FieldValidationError struct {
	Key     string `json:"key"`
	Message string `json:"message"`
}

// FieldValidationErrors is returned from CreateSubmission when the payload
// fails against the form definition. Empty means valid.
type FieldValidationErrors []FieldValidationError

func (e FieldValidationErrors) Error() string {
	parts := make([]string, 0, len(e))
	for _, fe := range e {
		parts = append(parts, fmt.Sprintf("field %s: %s", fe.Key, fe.Message))
	}
	return strings.Join(parts, "; ")
}

var emailValidator = validator.New()

// validateResponses checks a submission payload against the form's field
// definitions: unknown keys rejected, required enforced (blank counts as
// missing), values type-checked per field_type, and select-family values
// matched against the field's configured options. Rule-engine checks
// (min/max/pattern from the validation JSONB) are intentionally deferred
// until the builder UI authors those rules.
func validateResponses(fields []repo.FormField, responses map[string]interface{}) FieldValidationErrors {
	byKey := make(map[string]repo.FormField, len(fields))
	for _, f := range fields {
		byKey[f.Key] = f
	}

	var errs FieldValidationErrors
	for key := range responses {
		if _, ok := byKey[key]; !ok {
			errs = append(errs, FieldValidationError{Key: key, Message: "unknown field"})
		}
	}
	for _, f := range fields {
		val, present := responses[f.Key]
		if isMissing(val, present) {
			if f.IsRequired {
				errs = append(errs, FieldValidationError{Key: f.Key, Message: "required"})
			}
			continue
		}
		if msg := checkFieldType(f, val); msg != "" {
			errs = append(errs, FieldValidationError{Key: f.Key, Message: msg})
		}
	}
	return errs
}

// isMissing treats absent, null, blank-string and empty-array answers as
// "not answered" for required-field purposes.
func isMissing(val interface{}, present bool) bool {
	if !present || val == nil {
		return true
	}
	switch v := val.(type) {
	case string:
		return strings.TrimSpace(v) == ""
	case []interface{}:
		return len(v) == 0
	case map[string]interface{}:
		return len(v) == 0
	default:
		return false
	}
}

func checkFieldType(f repo.FormField, val interface{}) string {
	switch f.FieldType {
	case "text", "textarea", "richtext", "phone":
		if _, ok := val.(string); !ok {
			return fmt.Sprintf("must be a string for %s field", f.FieldType)
		}
		return ""
	case "number":
		if _, ok := val.(float64); !ok {
			return "must be a number"
		}
		return ""
	case "email":
		s, ok := val.(string)
		if !ok {
			return "must be a string"
		}
		if err := emailValidator.Var(s, "email"); err != nil {
			return "must be a valid email address"
		}
		return ""
	case "date":
		s, ok := val.(string)
		if !ok {
			return "must be a string"
		}
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			if _, err2 := time.Parse("2006-01-02", s); err2 != nil {
				return "must be a date (RFC3339 or YYYY-MM-DD)"
			}
		}
		return ""
	case "checkbox":
		if _, ok := val.(bool); !ok {
			return "must be true or false"
		}
		return ""
	case "radio", "select":
		if !isScalar(val) {
			return "must be a single value"
		}
		if opts := fieldOptions(f.Options); opts != nil && !containsOption(opts, val) {
			return "value is not one of the allowed options"
		}
		return ""
	case "multiselect":
		arr, ok := val.([]interface{})
		if !ok {
			return "must be an array of values"
		}
		if opts := fieldOptions(f.Options); opts != nil {
			for _, item := range arr {
				if !isScalar(item) || !containsOption(opts, item) {
					return "contains a value not in the allowed options"
				}
			}
		}
		return ""
	case "file":
		// Stored as a file URL/ID reference; content itself can't be
		// validated here — presence (required) + string shape only.
		if _, ok := val.(string); !ok {
			return "must be a string file reference"
		}
		return ""
	default:
		return ""
	}
}

func isScalar(val interface{}) bool {
	switch val.(type) {
	case string, float64, bool:
		return true
	default:
		return false
	}
}

// fieldOptions normalizes the free-form options JSONB into a comparable
// candidate list. Accepts ["a"], [{value}], and {choices:[...]} shapes.
// Returns nil when options are absent/unparseable, meaning membership is
// not enforced rather than failing open-coded guesses.
func fieldOptions(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var decoded interface{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil
	}
	switch v := decoded.(type) {
	case []interface{}:
		return optionCandidates(v)
	case map[string]interface{}:
		for _, k := range []string{"choices", "options", "values", "items"} {
			if arr, ok := v[k].([]interface{}); ok {
				return optionCandidates(arr)
			}
		}
		return nil
	default:
		return nil
	}
}

func optionCandidates(items []interface{}) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		switch v := item.(type) {
		case string:
			out = append(out, v)
		case float64, bool:
			out = append(out, fmt.Sprintf("%v", v))
		case map[string]interface{}:
			for _, k := range []string{"value", "id", "key", "label", "name"} {
				if s, ok := v[k]; ok && isScalar(s) {
					out = append(out, fmt.Sprintf("%v", s))
					break
				}
			}
		}
	}
	return out
}

func containsOption(opts []string, val interface{}) bool {
	want := fmt.Sprintf("%v", val)
	for _, o := range opts {
		if o == want {
			return true
		}
	}
	return false
}
