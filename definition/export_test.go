package definition

import "slices"

// Internal values the external tests check against the schema and README.
var (
	ExtractTypesForTest     = extractTypes
	DataFormatsForTest      = dataFormats
	DataModesForTest        = dataModes
	CheckTypesForTest       = checkTypes
	FailModesForTest        = failModes
	PicksForTest            = picks
	JSONKindsForTest        = jsonKinds
	HTTPVersionsForTest     = httpVersions
	TLSVersionsForTest      = tlsVersions
	LoadTypesForTest        = loadTypes
	BodyTypesForTest        = bodyTypes
	ResponseTypesForTest    = responseTypes
	MinEngineReleaseForTest = minEngineRelease
	URLHostsForTest         = urlHosts
	IsNonPublicHostForTest  = isNonPublicHost
	ComparisonKindsForTest  = comparisonKinds
)

// MaxKeptForTest is how many problems or paths an error keeps, and
// MaxShownForTest how many its message lists.
const (
	MaxKeptForTest  = maxKept
	MaxShownForTest = maxShown
)

// CheckRuleForTest is a copy of what a check type allows in Parse.
type CheckRuleForTest struct {
	Ops                          []string
	Selector                     string
	StringValue, NoEmptyContains bool
}

// CheckRulesForTest copies Parse's check rules, so the schema generator
// and its tests read the one table Parse applies.
func CheckRulesForTest() map[CheckType]CheckRuleForTest {
	out := make(map[CheckType]CheckRuleForTest, len(checkRules))
	for t, r := range checkRules {
		out[t] = CheckRuleForTest{
			Ops:             slices.Clone(r.ops),
			Selector:        r.selector,
			StringValue:     r.stringValue,
			NoEmptyContains: r.noEmptyContains,
		}
	}
	return out
}

// UpgradeNoteCodesForTest returns every note code UpgradeV1 writes.
func UpgradeNoteCodesForTest() map[string]bool {
	out := map[string]bool{"validate_to_check": true}
	for c := range noteTexts {
		out[c] = true
	}
	return out
}

// UpgradeMessagesForTest returns every note message UpgradeV1 writes.
func UpgradeMessagesForTest() map[string]bool {
	out := map[string]bool{}
	for _, t := range noteTexts {
		out[t.msg] = true
	}
	for _, m := range validateMessages {
		out[m] = true
	}
	return out
}
