package middleware

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"
)

// MaxBodyBytes caps JSON request bodies. The largest legitimate body
// (ChangePasswordRequest) is under 400 bytes, so 16 KiB leaves ~40x headroom.
const MaxBodyBytes = 16 << 10

// MaxPasswordBytes is bcrypt's input limit; longer passwords fail to hash.
const MaxPasswordBytes = 72

var (
	reUpper   = regexp.MustCompile(`[A-Z]`)
	reLower   = regexp.MustCompile(`[a-z]`)
	reDigit   = regexp.MustCompile(`[0-9]`)
	reSpecial = regexp.MustCompile(`[!@#$%^&*()_+\-=\[\]{};':"\\|,.<>\/?~]`)
)

// ValidatePassword enforces password complexity and bcrypt's 72-byte limit.
func ValidatePassword(password string) error {
	if len(password) < 12 {
		return errors.New("password too short")
	}
	if len(password) > MaxPasswordBytes {
		return errors.New("password exceeds 72 bytes")
	}
	if !reUpper.MatchString(password) {
		return errors.New("password must contain at least one uppercase letter")
	}
	if !reLower.MatchString(password) {
		return errors.New("password must contain at least one lowercase letter")
	}
	if !reDigit.MatchString(password) {
		return errors.New("password must contain at least one digit")
	}
	if !reSpecial.MatchString(password) {
		return errors.New("password must contain at least one special character")
	}
	return nil
}

// Normalizer may be implemented by request structs to canonicalize fields
// (e.g. trimming and lowercasing emails) before struct validation runs.
type Normalizer interface {
	Normalize()
}

var Validate *validator.Validate

func init() {
	Validate = validator.New()

	// safe_string rejects angle brackets as defense in depth against HTML
	// injection in values that may later be rendered.
	Validate.RegisterValidation("safe_string", func(fl validator.FieldLevel) bool {
		val := fl.Field().String()
		return !strings.ContainsAny(val, "<>")
	})

	// max_bytes=N checks UTF-8 byte length (unlike validator's max=N which counts runes).
	Validate.RegisterValidation("max_bytes", func(fl validator.FieldLevel) bool {
		limit, err := strconv.Atoi(fl.Param())
		if err != nil || limit < 0 {
			panic("max_bytes: invalid parameter " + fl.Param())
		}
		return len(fl.Field().String()) <= limit
	})

	// strong_password enforces ValidatePassword (12-72 bytes + upper/lower/digit/special).
	Validate.RegisterValidation("strong_password", func(fl validator.FieldLevel) bool {
		return ValidatePassword(fl.Field().String()) == nil
	})

	// uint_lte=N accepts a base-10 unsigned integer string whose value is <= N.
	Validate.RegisterValidation("uint_lte", func(fl validator.FieldLevel) bool {
		limit, err := strconv.ParseUint(fl.Param(), 10, 64)
		if err != nil {
			panic("uint_lte: invalid parameter " + fl.Param())
		}
		v, err := strconv.ParseUint(fl.Field().String(), 10, 64)
		return err == nil && v <= limit
	})

	// date_or_rfc3339 accepts a calendar date (2006-01-02) or an RFC 3339 timestamp.
	Validate.RegisterValidation("date_or_rfc3339", func(fl validator.FieldLevel) bool {
		val := fl.Field().String()
		if _, err := time.Parse("2006-01-02", val); err == nil {
			return true
		}
		_, err := time.Parse(time.RFC3339, val)
		return err == nil
	})
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// ValidateBody is a generic middleware that decodes a JSON object body into
// struct T, runs Normalize() if T implements Normalizer, validates it using
// validator/v10, and passes it to the next handler.
// Bodies over MaxBodyBytes get 413; non-object/null/empty bodies, unknown
// fields, trailing data, or failed validation rules get 400.
func ValidateBody[T any](next func(http.ResponseWriter, *http.Request, T)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)

		bodyBytes, err := io.ReadAll(r.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSONError(w, http.StatusRequestEntityTooLarge, "Request body too large")
				return
			}
			slog.Warn("Failed to read request body", "error", err)
			writeJSONError(w, http.StatusBadRequest, "Invalid JSON format")
			return
		}

		trimmed := bytes.TrimSpace(bodyBytes)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			writeJSONError(w, http.StatusBadRequest, "Invalid JSON format")
			return
		}

		var req T
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			slog.Warn("Failed to decode JSON body", "error", err, "type", fmt.Sprintf("%T", req))
			writeJSONError(w, http.StatusBadRequest, "Invalid JSON format")
			return
		}

		// Exactly one JSON value is allowed.
		if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			writeJSONError(w, http.StatusBadRequest, "Invalid JSON format")
			return
		}

		if n, ok := any(&req).(Normalizer); ok {
			n.Normalize()
		}

		if err := Validate.Struct(&req); err != nil {
			slog.Warn("Body validation failed", "error", err, "type", fmt.Sprintf("%T", req))
			writeJSONError(w, http.StatusBadRequest, "Validation failed. Please check your inputs.")
			return
		}

		next(w, r, req)
	}
}

// ValidateQuery is a generic middleware that decodes URL query parameters into
// struct T (matched by `json` tag; fields must be strings), validates it, and
// passes it to the next handler. Unknown or repeated parameters get 400.
func ValidateQuery[T any](next func(http.ResponseWriter, *http.Request, T)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req T

		query, err := parseStrictQuery(r.URL.RawQuery)
		if err != nil {
			slog.Warn("Query parse failed", "error", err, "type", fmt.Sprintf("%T", req))
			writeJSONError(w, http.StatusBadRequest, "Invalid query parameters.")
			return
		}

		jsonBytes, err := json.Marshal(query)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid query parameters.")
			return
		}
		dec := json.NewDecoder(bytes.NewReader(jsonBytes))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			slog.Warn("Query decode failed", "error", err, "type", fmt.Sprintf("%T", req))
			writeJSONError(w, http.StatusBadRequest, "Invalid query parameters.")
			return
		}

		if err := Validate.Struct(&req); err != nil {
			slog.Warn("Query validation failed", "error", err, "type", fmt.Sprintf("%T", req))
			writeJSONError(w, http.StatusBadRequest, "Invalid query parameters.")
			return
		}

		next(w, r, req)
	}
}

// parseStrictQuery parses a raw query string into single-valued parameters,
// rejecting malformed encoding and repeated keys (HTTP parameter pollution).
func parseStrictQuery(raw string) (map[string]string, error) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(values))
	for k, v := range values {
		if len(v) != 1 {
			return nil, fmt.Errorf("parameter %q repeated", k)
		}
		out[k] = v[0]
	}
	return out, nil
}
