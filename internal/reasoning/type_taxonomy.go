package reasoning

import (
	"regexp"
	"strings"
)

var (
	rePhoneNumValue = regexp.MustCompile(`^\+?[0-9][0-9() -]{6,}[0-9]$`)
	reCurrencyValue = regexp.MustCompile(`(?i)^(?:[$€£]\s*\d+(?:[.,]\d+)?|\d+(?:[.,]\d+)?\s*(?:usd|eur|chf|gbp|sats?|btc|bsv|dollars?))$`)
	reDurationValue = regexp.MustCompile(`(?i)^(?:every\s+)?\d+\s*(?:ms|s|sec|secs|seconds?|m|min|mins|minutes?|h|hr|hrs|hours?|d|days?|weeks?|months?|years?)$`)
	reVersionValue  = regexp.MustCompile(`(?i)^(?:v\d+(?:\.\d+)*|[a-z][a-z0-9_-]*\s+\d+(?:\.\d+)*)$`)
	rePortValue     = regexp.MustCompile(`^\d{2,5}$`)
)

var categoryNounToType = map[string]string{
	"phone":          "smartphone",
	"phones":         "smartphone",
	"smartphone":     "smartphone",
	"smartphones":    "smartphone",
	"cellphone":      "smartphone",
	"mobile":         "smartphone",
	"handy":          "smartphone",
	"lieblingshandy": "smartphone",

	"car":           "vehicle",
	"cars":          "vehicle",
	"vehicle":       "vehicle",
	"vehicles":      "vehicle",
	"automobile":    "vehicle",
	"auto":          "vehicle",
	"lieblingsauto": "vehicle",
	"truck":         "vehicle",
	"suv":           "vehicle",

	"country":  "location",
	"city":     "location",
	"location": "location",
	"place":    "location",
	"region":   "location",
	"vault":    "location",

	"port": "port",

	"database": "database_engine",
	"db":       "database_engine",
	"engine":   "database_engine",

	"version": "version",

	"refund":  "currency_amount",
	"bonus":   "currency_amount",
	"credit":  "currency_amount",
	"amount":  "currency_amount",
	"price":   "currency_amount",
	"balance": "currency_amount",

	"timeout":  "duration",
	"duration": "duration",
	"cadence":  "duration",
	"interval": "duration",

	"number":       "phone_number",
	"phone_number": "phone_number",
}

var canonicalCategorySlug = map[string]string{
	"phone":          "phone",
	"phones":         "phone",
	"smartphone":     "phone",
	"smartphones":    "phone",
	"cellphone":      "phone",
	"mobile":         "phone",
	"handy":          "phone",
	"lieblingshandy": "phone",

	"car":           "car",
	"cars":          "car",
	"vehicle":       "car",
	"vehicles":      "car",
	"automobile":    "car",
	"auto":          "car",
	"lieblingsauto": "car",

	"database": "database",
	"db":       "database",
}

var knownLocationValues = map[string]bool{
	"uk": true, "united kingdom": true, "england": true, "britain": true, "london": true,
	"thailand": true, "bangkok": true, "zurich": true, "zurich vault": true, "switzerland": true,
	"germany": true, "berlin": true, "usa": true, "united states": true, "madrid": true,
	"spain": true, "singapore": true, "tokyo": true, "japan": true, "france": true, "paris": true,
}

var knownDatabaseValues = map[string]bool{
	"postgres": true, "postgresql": true, "mysql": true, "mariadb": true,
	"sqlite": true, "redis": true, "mongodb": true, "cockroachdb": true,
}

var knownSmartphoneValues = map[string]bool{
	"iphone": true, "pixel": true, "galaxy": true, "motorola": true,
}

var knownVehicleValues = map[string]bool{
	"ferrari": true, "tesla": true, "porsche": true, "lamborghini": true, "toyota": true,
}

// CanonicalCategoryNoun normalizes synonyms and multilingual category nouns ("favourite" / "handy" -> "phone", "auto" -> "car").
func CanonicalCategoryNoun(raw string) string {
	k := strings.ToLower(strings.TrimSpace(raw))
	if slug, ok := canonicalCategorySlug[k]; ok {
		return slug
	}
	k = strings.ReplaceAll(k, " ", "_")
	return k
}

// InferObjectType determines the canonical ObjectType from an explicit category noun and/or value literal.
func InferObjectType(categoryNoun, objectVal string) string {
	cat := strings.ToLower(strings.TrimSpace(categoryNoun))
	val := strings.TrimSpace(objectVal)
	valLow := strings.ToLower(val)

	// Special case: "Customer #9912 phone is +41-44-555-0199" -> phone_number, not smartphone hardware!
	if rePhoneNumValue.MatchString(val) && strings.ContainsAny(val, "+-") {
		return "phone_number"
	}
	if cat != "" {
		if t, ok := categoryNounToType[cat]; ok {
			return t
		}
	}
	if val == "" {
		return "entity"
	}
	if reCurrencyValue.MatchString(val) {
		return "currency_amount"
	}
	if reDurationValue.MatchString(val) {
		return "duration"
	}
	if knownLocationValues[valLow] || strings.HasSuffix(valLow, " vault") {
		return "location"
	}
	if knownDatabaseValues[valLow] {
		return "database_engine"
	}
	for db := range knownDatabaseValues {
		if strings.HasPrefix(valLow, db+" ") {
			return "database_engine"
		}
	}
	for sp := range knownSmartphoneValues {
		if valLow == sp || strings.HasPrefix(valLow, sp+" ") {
			return "smartphone"
		}
	}
	for vh := range knownVehicleValues {
		if valLow == vh || strings.HasPrefix(valLow, vh+" ") {
			return "vehicle"
		}
	}
	if reVersionValue.MatchString(val) {
		return "version"
	}
	if cat == "port" && rePortValue.MatchString(val) {
		return "port"
	}
	switch valLow {
	case "production", "staging", "development", "testnet", "mainnet":
		return "environment"
	case "active", "inactive", "enabled", "disabled":
		return "status"
	}
	return "entity"
}

// InferSubjectType classifies a subject string into a broad semantic sort ("user", "person", "customer", "service", "entity").
func InferSubjectType(subject string) string {
	s := strings.ToLower(strings.TrimSpace(subject))
	switch {
	case s == "user" || s == "i" || s == "me":
		return "user"
	case strings.HasPrefix(s, "customer"):
		return "customer"
	case strings.Contains(s, "postgres") || strings.Contains(s, "mysql") ||
		strings.Contains(s, "db") || strings.Contains(s, "node") ||
		strings.Contains(s, "api") || strings.Contains(s, "token") || strings.Contains(s, "key"):
		return "service"
	default:
		// Single capitalized proper name without technical suffixes defaults to person.
		raw := strings.TrimSpace(subject)
		if raw != "" && raw[0] >= 'A' && raw[0] <= 'Z' && !strings.Contains(raw, "#") && len(strings.Fields(raw)) <= 2 {
			return "person"
		}
		return "entity"
	}
}

// TypesCompatible returns true iff actualType satisfies expectedType in Nektar's deterministic sort lattice.
// Concrete disjoint sorts (e.g. smartphone vs vehicle, location vs port, currency_amount vs duration) always return false.
func TypesCompatible(expectedType, actualType string) bool {
	exp := strings.ToLower(strings.TrimSpace(expectedType))
	act := strings.ToLower(strings.TrimSpace(actualType))
	if exp == "" || exp == "entity" {
		return true
	}
	if exp == act {
		return true
	}
	// If expectedType is a specific concrete sort ("vehicle", "smartphone", "location", "port", "currency_amount", "duration"),
	// an untyped "entity" or a different concrete sort MUST NOT match when incompatible!
	if (exp == "version" && act == "database_engine") || (exp == "database_engine" && act == "version") {
		return true
	}
	if exp == "device" && act == "smartphone" {
		return true
	}
	return false
}
