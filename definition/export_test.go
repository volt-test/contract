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
