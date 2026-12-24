package memory

import (
	"errors"
	"fmt"
	"strconv"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// ConsolidationCandidateLimits bound deterministic candidate generation. Overflow
// is an error rather than silent sampling, so callers never mistake a partial
// scan for a complete workspace review.
type ConsolidationCandidateLimits struct {
	MaxRecords    int
	MaxInputBytes int
}

func DefaultConsolidationCandidateLimits() ConsolidationCandidateLimits {
	return ConsolidationCandidateLimits{MaxRecords: 64, MaxInputBytes: 64 * 1024}
}

// ConsolidationCandidate is a review hint only. SharedFeatures explain lexical
// overlap; ProtectedLiterals expose details a later proposal must preserve.
// Neither field authorizes a merge or deletion.
type ConsolidationCandidate struct {
	LeftID            string
	RightID           string
	ExactContentMatch bool
	SharedFeatures    []string
	ProtectedLiterals []string
}

var (
	errInvalidCandidateInput = errors.New("invalid consolidation candidate input")
	urlLiteralPattern        = regexp.MustCompile(`(?i)https?://[^\s<>"']+`)
	numberLiteralPattern     = regexp.MustCompile(`[+-]?(?:\d+(?:[.,]\d+)*(?:%|[a-zA-Z]+)?|\.\d+)`)
	identifierLiteralPattern = regexp.MustCompile(`(?:[A-Za-z_][A-Za-z0-9_]*[/.:#-][A-Za-z0-9_./:#-]+|#[0-9]+|\b[0-9a-fA-F]{7,40}\b)`)
	englishNegationPattern   = regexp.MustCompile(`(?i)(?:^|[^[:alnum:]_])(?:no|not|never|without|cannot|can't|mustn't)(?:$|[^[:alnum:]_])`)
	conditionalPattern       = regexp.MustCompile(`(?i)(?:^|[^[:alnum:]_])(?:if|unless|only if|provided that|when|may|might|must|should|shall|can|cannot)(?:$|[^[:alnum:]_])`)

	stopWords = map[string]struct{}{
		"a": {}, "an": {}, "and": {}, "are": {}, "as": {}, "at": {}, "be": {},
		"but": {}, "by": {}, "for": {}, "from": {}, "in": {}, "into": {},
		"is": {}, "it": {}, "of": {}, "on": {}, "or": {}, "that": {}, "the": {},
		"this": {}, "to": {}, "was": {}, "with": {}, "we": {}, "you": {},
		"的": {}, "了": {}, "和": {}, "是": {}, "在": {}, "与": {}, "及": {},
	}
)

// GenerateConsolidationCandidates returns stable, bounded lexical nominations for
// one workspace. It does not normalize stored content, mutate records, infer
// semantic equivalence, or apply consolidation.
func GenerateConsolidationCandidates(memories []DerivedMemory, limits ConsolidationCandidateLimits) ([]ConsolidationCandidate, error) {
	if limits.MaxRecords <= 0 || limits.MaxInputBytes <= 0 {
		return nil, fmt.Errorf("%w: positive record and byte limits are required", errInvalidCandidateInput)
	}
	if len(memories) > limits.MaxRecords {
		return nil, fmt.Errorf("%w: record limit exceeded (%d > %d)", errInvalidCandidateInput, len(memories), limits.MaxRecords)
	}
	if len(memories) == 0 {
		return nil, nil
	}

	workspace := memories[0].WorkspaceID
	seen := make(map[string]struct{}, len(memories))
	superseded := make(map[string]struct{})
	totalBytes := 0
	features := make([]map[string]struct{}, len(memories))
	protected := make([][]string, len(memories))
	for i, item := range memories {
		if err := item.Validate(); err != nil {
			return nil, fmt.Errorf("%w: memory %q: %v", errInvalidCandidateInput, item.ID, err)
		}
		if item.WorkspaceID != workspace || item.Status != DerivedMemoryActive {
			return nil, fmt.Errorf("%w: inputs must be active records from one workspace", errInvalidCandidateInput)
		}
		if !utf8.ValidString(item.Content) {
			return nil, fmt.Errorf("%w: memory %q content is not valid UTF-8", errInvalidCandidateInput, item.ID)
		}
		if _, ok := seen[item.ID]; ok {
			return nil, fmt.Errorf("%w: duplicate memory ID %q", errInvalidCandidateInput, item.ID)
		}
		seen[item.ID] = struct{}{}
		budgetFields := []string{
			item.ID, item.WorkspaceID, string(item.Kind), string(item.Status), item.Content,
			strconv.FormatInt(int64(item.Revision), 10),
			item.CreatedAt.UTC().Format(time.RFC3339Nano),
			item.UpdatedAt.UTC().Format(time.RFC3339Nano),
		}
		budgetFields = append(budgetFields, item.SupersedesIDs...)
		for _, source := range item.Sources {
			budgetFields = append(budgetFields, source.WorkspaceID, string(source.Kind), source.ID)
			if !source.ObservedAt.IsZero() {
				budgetFields = append(budgetFields, source.ObservedAt.UTC().Format(time.RFC3339Nano))
			}
		}
		for _, field := range budgetFields {
			if len(field) > limits.MaxInputBytes-totalBytes {
				return nil, fmt.Errorf("%w: input byte limit exceeded (%d + %d > %d)", errInvalidCandidateInput, totalBytes, len(field), limits.MaxInputBytes)
			}
			totalBytes += len(field)
		}
		features[i] = memoryLexicalFeatures(item.Content)
		protected[i] = memoryProtectedLiterals(item.Content)
		for _, source := range item.Sources {
			protected[i] = append(protected[i], "source:"+source.WorkspaceID+":"+string(source.Kind)+":"+source.ID)
			if !source.ObservedAt.IsZero() {
				protected[i] = append(protected[i], "observed_at:"+source.ObservedAt.UTC().Format(time.RFC3339Nano))
			}
		}
		protected[i] = uniqueSorted(protected[i])
		for _, parentID := range item.SupersedesIDs {
			superseded[parentID] = struct{}{}
		}
	}

	if len(memories) < 2 {
		return nil, nil
	}

	candidates := make([]ConsolidationCandidate, 0)
	for i := 0; i < len(memories); i++ {
		for j := i + 1; j < len(memories); j++ {
			left, right := memories[i], memories[j]
			if _, old := superseded[left.ID]; old {
				continue
			}
			if _, old := superseded[right.ID]; old {
				continue
			}
			if left.Kind != right.Kind {
				continue
			}
			exact := left.Content == right.Content
			shared := intersectSortedFeatures(features[i], features[j])
			if !exact && len(shared) < 2 {
				continue
			}
			literals := uniqueSorted(append(append([]string(nil), protected[i]...), protected[j]...))
			a, b := left.ID, right.ID
			if b < a {
				a, b = b, a
			}
			candidates = append(candidates, ConsolidationCandidate{
				LeftID: a, RightID: b, ExactContentMatch: exact,
				SharedFeatures: shared, ProtectedLiterals: literals,
			})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].LeftID != candidates[j].LeftID {
			return candidates[i].LeftID < candidates[j].LeftID
		}
		return candidates[i].RightID < candidates[j].RightID
	})
	return candidates, nil
}

func memoryLexicalFeatures(content string) map[string]struct{} {
	normalized := norm.NFKC.String(cases.Fold().String(content))
	normalized = strings.Join(strings.Fields(normalized), " ")
	runes := []rune(normalized)
	features := make(map[string]struct{})
	var token []rune
	flush := func() {
		if len(token) == 0 {
			return
		}
		word := string(token)
		if _, stop := stopWords[word]; !stop && len([]rune(word)) >= 2 {
			features["w:"+word] = struct{}{}
		}
		token = token[:0]
	}
	for i := 0; i < len(runes); {
		r := runes[i]
		if isCJK(r) {
			flush()
			end := i
			for end < len(runes) && isCJK(runes[end]) {
				end++
			}
			run := runes[i:end]
			if len(run) == 2 {
				features["c:"+string(run)] = struct{}{}
			}
			for k := 0; k+3 <= len(run); k++ {
				features["c:"+string(run[k:k+3])] = struct{}{}
			}
			i = end
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '\'' {
			token = append(token, r)
		} else {
			flush()
		}
		i++
	}
	flush()
	return features
}

func isCJK(r rune) bool {
	return (r >= 0x3400 && r <= 0x4DBF) || (r >= 0x4E00 && r <= 0x9FFF) ||
		(r >= 0xF900 && r <= 0xFAFF) || (r >= 0x20000 && r <= 0x2FA1F)
}

func memoryProtectedLiterals(content string) []string {
	found := make([]string, 0)
	for _, url := range urlLiteralPattern.FindAllString(content, -1) {
		found = append(found, strings.TrimRight(url, ".,;:!?)]}"))
	}
	found = append(found, numberLiteralPattern.FindAllString(content, -1)...)
	found = append(found, identifierLiteralPattern.FindAllString(content, -1)...)
	for _, match := range englishNegationPattern.FindAllString(strings.ToLower(content), -1) {
		found = append(found, strings.TrimSpace(match))
	}
	for _, match := range conditionalPattern.FindAllString(strings.ToLower(content), -1) {
		found = append(found, strings.TrimSpace(match))
	}
	for _, word := range []string{"不要", "不能", "不得", "禁止", "未", "不", "无", "如果", "除非", "仅当", "只有", "必须", "可以", "可能", "应当"} {
		if strings.Contains(content, word) {
			found = append(found, word)
		}
	}
	return uniqueSorted(found)
}

func intersectSortedFeatures(left, right map[string]struct{}) []string {
	out := make([]string, 0)
	for feature := range left {
		if _, ok := right[feature]; ok {
			out = append(out, feature)
		}
	}
	sort.Strings(out)
	return out
}

func uniqueSorted(values []string) []string {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value != "" {
			set[value] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for value := range set {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
