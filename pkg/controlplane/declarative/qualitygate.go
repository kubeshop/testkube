package declarative

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	qualitygatesv1 "github.com/kubeshop/testkube/api/qualitygates/v1alpha1"
	"github.com/kubeshop/testkube/pkg/expressions"
)

// The Control Plane's limits on a Quality Gate. A subject is part of a unique
// index key there, so the subject limits keep the largest one well under the
// size Postgres allows for a key.
const (
	MaxQualityGateNameLength = 63
	maxQualityGateSubject    = 10
	maxQualityGateTagKey     = 63
	maxQualityGateTagValue   = 128
	maxQualityGatePass       = 1000
	maxQualityGatePrompt     = 500
	maxQualityGateInputs     = 20
	maxQualityGateInputName  = 63
	maxQualityGateInputValue = 2000
	maxQualityGateInputDesc  = 500
	maxQualityGateEnumValues = 100
	maxQualityGateCollabs    = 50
	maxQualityGateEmail      = 254
)

// The variables a pass expression can read.
const (
	passExecutions = "executions"
	passExecution  = "execution"
)

var (
	qualityGateNamePattern      = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	qualityGateInputNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
)

func normalizeQualityGate(g *qualitygatesv1.QualityGate) field.ErrorList {
	errs := validateQualityGateName(g.Name, field.NewPath("metadata", "name"))
	return append(errs, normalizeQualityGateSpec(&g.Spec, field.NewPath("spec"))...)
}

func validateQualityGateName(name string, path *field.Path) field.ErrorList {
	switch {
	case name == "":
		return field.ErrorList{field.Required(path, "the gate's name")}
	case len(name) > MaxQualityGateNameLength:
		return field.ErrorList{field.TooLong(path, name, MaxQualityGateNameLength)}
	case !qualityGateNamePattern.MatchString(name):
		return field.ErrorList{field.Invalid(path, name, "a gate name must consist of lower case letters, digits or '-', and start and end with a letter or digit (e.g. 'release')")}
	}
	return nil
}

// normalizeQualityGateSpec checks a gate the way the Control Plane does when
// it saves one, and sets what an export always writes: required on every
// check, and nothing for an empty where, decisions or inputs.
func normalizeQualityGateSpec(spec *qualitygatesv1.QualityGateSpec, path *field.Path) field.ErrorList {
	var errs field.ErrorList
	if len(spec.Subject) == 0 {
		spec.Subject = nil
	}
	subjectPath := path.Child("subject")
	if len(spec.Subject) > maxQualityGateSubject {
		errs = append(errs, field.TooMany(subjectPath, len(spec.Subject), maxQualityGateSubject))
	}
	subject := make(map[string]bool, len(spec.Subject))
	for i, key := range spec.Subject {
		keyPath := subjectPath.Index(i)
		if keyErrs := validateQualityGateTagKey(key, keyPath); len(keyErrs) > 0 {
			errs = append(errs, keyErrs...)
			continue
		}
		if subject[key] {
			errs = append(errs, field.Duplicate(keyPath, key))
		}
		subject[key] = true
	}

	if spec.Where != nil && len(spec.Where.Tags) == 0 {
		spec.Where = nil
	}
	if spec.Where != nil {
		tagsPath := path.Child("where", "tags")
		for _, key := range sortedKeys(spec.Where.Tags) {
			tagPath := tagsPath.Key(key)
			errs = append(errs, validateQualityGateTagKey(key, tagPath)...)
			errs = append(errs, validateQualityGateTagValue(spec.Where.Tags[key], tagPath)...)
			// A subject value would have to equal this tag too, so the gate
			// could judge only one subject.
			if subject[key] {
				errs = append(errs, field.Invalid(tagPath, key, "is also a subject key; remove it from one of them"))
			}
		}
	}

	checksPath := path.Child("checks")
	if len(spec.Checks) == 0 {
		errs = append(errs, field.Required(checksPath, "a gate needs at least one check"))
	}
	names := make(map[string]bool, len(spec.Checks))
	for i := range spec.Checks {
		check := &spec.Checks[i]
		checkPath := checksPath.Index(i)
		switch {
		case strings.TrimSpace(check.Name) == "":
			errs = append(errs, field.Required(checkPath.Child("name"), "every check needs a name"))
		case names[check.Name]:
			errs = append(errs, field.Duplicate(checkPath.Child("name"), check.Name))
		}
		names[check.Name] = true
		errs = append(errs, normalizeQualityGateCheck(check, checkPath)...)
	}

	if d := spec.Decisions; d != nil {
		decisionsPath := path.Child("decisions")
		errs = append(errs, validateQualityGateCollaborators(d.Waive, decisionsPath.Child("waive"))...)
		errs = append(errs, validateQualityGateCollaborators(d.Hold, decisionsPath.Child("hold"))...)
		if len(d.Waive) == 0 && len(d.Hold) == 0 {
			spec.Decisions = nil
		}
	}
	return errs
}

func normalizeQualityGateCheck(check *qualitygatesv1.QualityGateCheck, path *field.Path) field.ErrorList {
	if check.Required == nil {
		check.Required = ptr.To(true)
	}
	switch {
	case check.WorkflowRef != nil && check.Manual != nil:
		return field.ErrorList{field.Forbidden(path.Child("manual"), "set only one of workflowRef and manual")}
	case check.WorkflowRef != nil:
		errs := validateQualityGateWorkflowRef(check.WorkflowRef, path.Child("workflowRef"))
		return append(errs, validateQualityGatePass(check, path.Child("pass"))...)
	case check.Manual != nil:
		var errs field.ErrorList
		if check.Pass != "" {
			errs = append(errs, field.Forbidden(path.Child("pass"), "only a check with a workflowRef has a pass expression"))
		}
		return append(errs, normalizeQualityGateManual(check.Manual, path.Child("manual"))...)
	}
	return field.ErrorList{field.Required(path, "set workflowRef, for a check decided by Test Workflow Executions, or manual, for a check a person approves")}
}

func validateQualityGateWorkflowRef(ref *qualitygatesv1.QualityGateWorkflowRef, path *field.Path) field.ErrorList {
	switch {
	case ref.Name != "" && ref.Selector != nil:
		return field.ErrorList{field.Forbidden(path.Child("selector"), "set only one of name and selector")}
	case ref.Name == "" && ref.Selector == nil:
		return field.ErrorList{field.Required(path, "set a Test Workflow name or a selector")}
	case ref.Selector != nil && len(ref.Selector.MatchLabels) == 0:
		return field.ErrorList{field.Required(path.Child("selector", "matchLabels"), "a selector without labels would match every Test Workflow")}
	}
	return nil
}

// A pass is the subset of expressions whose values never grow past a small
// multiple of what it reads, so the Control Plane, which runs it on every
// evaluation, needs no more memory or time than the Executions take. Size
// grows only where something copies, repeats or escapes a value: tojson and
// toyaml escape again at each level (32 of them around one quote make 12 GiB),
// map and split make a value per item, join and string + repeat what they are
// given, range and jq make values from a number. So a pass:
//
//   - calls only qualityGatePassFunctions, each of which gives at most what it
//     is given: a number, a bool, one of its arguments or a part of one, a list
//     with some of its items (filter), a part of each item (a wildcard), or a
//     string once from a list (string);
//   - gives filter an expression that reads only its item (_) and does not go
//     through a list again, so it costs one step per item;
//   - gives _wc only a path under its item (_.value.b, as a.*.b writes it), so
//     it cannot compute a bigger value per item;
//   - joins values at most maxQualityGatePassConcats times, strings included:
//     each + counts once, and so does each argument after the first of a
//     function that joins its arguments (qualityGatePassJoins: string and
//     hash, whose string(a, a, a) is a + a + a), so a value is repeated only
//     as often as it is written.
//
// The Control Plane checks a stored pass with QualityGatePassProblems again
// before it runs it.
var qualityGatePassFunctions = []string{
	"_wc", "any", "at", "bool", "ceil", "date", "filter", "float", "floor", "hash", "int", "len",
	"round", "string", "trim",
}

// qualityGatePassJoins are the functions a pass may call that join their
// arguments into one value, so each argument after the first counts toward
// maxQualityGatePassConcats as a + does.
var qualityGatePassJoins = []string{"hash", "string"}

// maxQualityGatePassConcats is how many times a pass may join values: each +,
// and each argument after the first of a qualityGatePassJoins function.
const maxQualityGatePassConcats = 16

// QualityGatePassProblems returns what a parsed pass reads, calls and
// computes, and every way it leaves the subset a Quality Gate check may run:
// see qualityGatePassFunctions. It runs nothing. An error is a string the pass
// hands filter or a wildcard that is not fixed, which no check can read. What
// the pass may read (executions and execution) is checked separately, since it
// depends on the check.
func QualityGatePassProblems(expr expressions.Expression) (expressions.Usage, []string, error) {
	uses, err := expressions.Uses(expr)
	if err != nil {
		return expressions.Usage{}, nil, err
	}
	var problems []string
	for _, fn := range sortedKeys(uses.Calls) {
		if !slices.Contains(qualityGatePassFunctions, fn) {
			problems = append(problems, fn+"() is not one of the functions a pass may call ("+strings.Join(qualityGatePassFunctions[1:], ", ")+", and wildcards such as executions.*.status)")
		}
	}
	joins := uses.Operators["+"]
	for _, fn := range qualityGatePassJoins {
		joins += uses.ExtraArguments[fn]
	}
	if joins > maxQualityGatePassConcats {
		problems = append(problems, fmt.Sprintf("joins values %d times (each + and each argument of string() or hash() after the first); a pass may join them at most %d times", joins, maxQualityGatePassConcats))
	}
	for _, s := range uses.Compiled {
		switch s.Function {
		case "filter":
			for _, name := range sortedKeys(s.Usage.Reads) {
				if name != "_" && !strings.HasPrefix(name, "_.") {
					problems = append(problems, fmt.Sprintf("the expression of filter() reads %s; it may read only its item, such as _.value.status", name))
				}
			}
			for _, fn := range []string{"filter", "_wc"} {
				if _, ok := s.Usage.Calls[fn]; ok {
					problems = append(problems, "the expression of filter() goes through a list again (filter() or a wildcard); filter the list in steps instead")
					break
				}
			}
		case "_wc":
			if !s.Accessor {
				problems = append(problems, fmt.Sprintf("_wc() takes only a path under its item, as a wildcard such as executions.*.status writes it, not %q", s.Expression))
			}
		}
	}
	return uses, problems, nil
}

// validateQualityGatePass checks, without running it, that a pass expression
// parses, stays in the subset QualityGatePassProblems allows, and reads only
// what the evaluator gives it: executions, and execution when the check names
// one Test Workflow. With a selector the number of members changes as labels
// do, so execution could stop being set long after the gate was saved.
func validateQualityGatePass(check *qualitygatesv1.QualityGateCheck, path *field.Path) field.ErrorList {
	if check.Pass == "" {
		return nil
	}
	if utf8.RuneCountInString(check.Pass) > maxQualityGatePass {
		return field.ErrorList{field.TooLong(path, field.OmitValueType{}, maxQualityGatePass)}
	}
	// Parsed, not compiled: Compile runs every call on constant arguments, so a short pass such as
	// len(range(1000000000000)) would ask for terabytes here, on testkube apply and on the Control
	// Plane alike.
	expr, err := expressions.Parse(check.Pass)
	if err != nil {
		return field.ErrorList{field.Invalid(path, check.Pass, "not a valid expression: "+err.Error()+"; write a bare expression without {{ }}, such as execution.status == \"passed\"")}
	}
	// Uses, not Accessors and Functions: filter and wildcards compile a string when they run, and
	// what that string reads and calls is hidden from both, so eval("secrets.token != ''") would
	// pass.
	uses, problems, err := QualityGatePassProblems(expr)
	if err != nil {
		return field.ErrorList{field.Invalid(path, check.Pass, err.Error())}
	}
	var errs field.ErrorList
	for _, problem := range problems {
		errs = append(errs, field.Invalid(path, check.Pass, problem))
	}
	for _, accessor := range sortedKeys(uses.Reads) {
		root, _, _ := strings.Cut(accessor, ".")
		switch root {
		case passExecutions:
		case passExecution:
			if check.WorkflowRef.Name == "" {
				errs = append(errs, field.Invalid(path, check.Pass, "reads execution, which is set only for a check that names one Test Workflow; read executions instead"))
			}
		default:
			errs = append(errs, field.Invalid(path, check.Pass, "reads "+strconv.Quote(root)+", which a check does not have; read execution or executions"))
		}
	}
	return errs
}

func normalizeQualityGateManual(manual *qualitygatesv1.QualityGateManualCheck, path *field.Path) field.ErrorList {
	var errs field.ErrorList
	if utf8.RuneCountInString(manual.Prompt) > maxQualityGatePrompt {
		errs = append(errs, field.TooLong(path.Child("prompt"), field.OmitValueType{}, maxQualityGatePrompt))
	}
	if len(manual.Inputs) == 0 {
		manual.Inputs = nil
	}
	inputsPath := path.Child("inputs")
	if len(manual.Inputs) > maxQualityGateInputs {
		errs = append(errs, field.TooMany(inputsPath, len(manual.Inputs), maxQualityGateInputs))
	}
	for _, name := range sortedKeys(manual.Inputs) {
		errs = append(errs, validateQualityGateInput(name, manual.Inputs[name], inputsPath.Key(name))...)
	}
	if len(manual.Approvers) == 0 {
		manual.Approvers = nil
	}
	return append(errs, validateQualityGateCollaborators(manual.Approvers, path.Child("approvers"))...)
}

func qualityGateInputType(input qualitygatesv1.QualityGateManualInput) string {
	if input.Type == "" {
		return qualitygatesv1.ManualInputTypeString
	}
	return input.Type
}

func validateQualityGateInput(name string, input qualitygatesv1.QualityGateManualInput, path *field.Path) field.ErrorList {
	var errs field.ErrorList
	if len(name) > maxQualityGateInputName || !qualityGateInputNamePattern.MatchString(name) {
		errs = append(errs, field.Invalid(path, name, "an input name must consist of up to 63 letters, digits, '-' or '_', starting with a letter or '_'"))
	}
	if utf8.RuneCountInString(input.Description) > maxQualityGateInputDesc {
		errs = append(errs, field.TooLong(path.Child("description"), field.OmitValueType{}, maxQualityGateInputDesc))
	}
	typ := qualityGateInputType(input)
	types := []string{qualitygatesv1.ManualInputTypeString, qualitygatesv1.ManualInputTypeInteger, qualitygatesv1.ManualInputTypeNumber, qualitygatesv1.ManualInputTypeBoolean}
	if !slices.Contains(types, typ) {
		return append(errs, field.NotSupported(path.Child("type"), input.Type, types))
	}

	isString := typ == qualitygatesv1.ManualInputTypeString
	isNumeric := typ == qualitygatesv1.ManualInputTypeInteger || typ == qualitygatesv1.ManualInputTypeNumber
	if !isString && (input.Pattern != "" || input.MinLength != nil || input.MaxLength != nil) {
		errs = append(errs, field.Forbidden(path, "pattern, minLength and maxLength apply only to a string"))
	}
	if !isNumeric && (input.Minimum != nil || input.Maximum != nil) {
		errs = append(errs, field.Forbidden(path, "minimum and maximum apply only to an integer or number"))
	}
	if typ == qualitygatesv1.ManualInputTypeBoolean && len(input.Enum) > 0 {
		errs = append(errs, field.Forbidden(path.Child("enum"), "a boolean has no enum"))
	}
	if len(input.Enum) > maxQualityGateEnumValues {
		errs = append(errs, field.TooMany(path.Child("enum"), len(input.Enum), maxQualityGateEnumValues))
	}
	if (input.MinLength != nil && *input.MinLength < 0) || (input.MaxLength != nil && *input.MaxLength < 0) {
		errs = append(errs, field.Invalid(path, field.OmitValueType{}, "minLength and maxLength must be zero or more"))
	}
	if input.MinLength != nil && input.MaxLength != nil && *input.MinLength > *input.MaxLength {
		errs = append(errs, field.Invalid(path.Child("minLength"), *input.MinLength, "must not be above maxLength"))
	}
	if input.Minimum != nil && input.Maximum != nil && *input.Minimum > *input.Maximum {
		errs = append(errs, field.Invalid(path.Child("minimum"), *input.Minimum, "must not be above maximum"))
	}
	var pattern *regexp.Regexp
	if input.Pattern != "" {
		var err error
		if pattern, err = regexp.Compile(input.Pattern); err != nil {
			errs = append(errs, field.Invalid(path.Child("pattern"), input.Pattern, "not a valid regular expression"))
		}
	}
	if len(errs) > 0 {
		return errs
	}
	// Each enum value and the default must be a value the input accepts, or
	// no approval could use them.
	for i, value := range input.Enum {
		if msg := checkQualityGateInputValue(input, pattern, value, false); msg != "" {
			errs = append(errs, field.Invalid(path.Child("enum").Index(i), value, msg))
		}
	}
	if input.Default != nil {
		if msg := checkQualityGateInputValue(input, pattern, *input.Default, true); msg != "" {
			errs = append(errs, field.Invalid(path.Child("default"), *input.Default, msg))
		}
	}
	return errs
}

// checkQualityGateInputValue returns why a value does not fit an input, or ""
// when it does. With useEnum false the enum is skipped, so the enum values
// themselves can be checked.
func checkQualityGateInputValue(input qualitygatesv1.QualityGateManualInput, pattern *regexp.Regexp, value string, useEnum bool) string {
	if utf8.RuneCountInString(value) > maxQualityGateInputValue {
		return "longer than 2000 characters"
	}
	switch qualityGateInputType(input) {
	case qualitygatesv1.ManualInputTypeString:
		length := int64(utf8.RuneCountInString(value))
		if input.MinLength != nil && length < *input.MinLength {
			return "shorter than minLength"
		}
		if input.MaxLength != nil && length > *input.MaxLength {
			return "longer than maxLength"
		}
		if pattern != nil && !pattern.MatchString(value) {
			return "does not match the pattern"
		}
	case qualitygatesv1.ManualInputTypeInteger:
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return "not an integer"
		}
		// Compared as integers: a float64 holds integers exactly only up to 2^53, so above it
		// 9007199254740993 would pass a maximum of 9007199254740992.
		if input.Minimum != nil && n < *input.Minimum {
			return "below the minimum"
		}
		if input.Maximum != nil && n > *input.Maximum {
			return "above the maximum"
		}
	case qualitygatesv1.ManualInputTypeNumber:
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return "not a number"
		}
		if msg := checkQualityGateInputRange(input, n); msg != "" {
			return msg
		}
	case qualitygatesv1.ManualInputTypeBoolean:
		if value != "true" && value != "false" {
			return "not true or false"
		}
	}
	if useEnum && len(input.Enum) > 0 && !slices.Contains(input.Enum, value) {
		return "not one of the enum values"
	}
	return ""
}

// checkQualityGateInputRange checks a number input's value against its bounds. An integer input
// compares as integers instead, which a float64 cannot do exactly above 2^53.
func checkQualityGateInputRange(input qualitygatesv1.QualityGateManualInput, n float64) string {
	if input.Minimum != nil && n < float64(*input.Minimum) {
		return "below the minimum"
	}
	if input.Maximum != nil && n > float64(*input.Maximum) {
		return "above the maximum"
	}
	return ""
}

func validateQualityGateCollaborators(collaborators []qualitygatesv1.QualityGateCollaborator, path *field.Path) field.ErrorList {
	var errs field.ErrorList
	if len(collaborators) > maxQualityGateCollabs {
		errs = append(errs, field.TooMany(path, len(collaborators), maxQualityGateCollabs))
	}
	for i, c := range collaborators {
		entryPath := path.Index(i)
		if c.Kind != qualitygatesv1.CollaboratorKindUser {
			errs = append(errs, field.NotSupported(entryPath.Child("kind"), c.Kind, []string{qualitygatesv1.CollaboratorKindUser}))
		}
		if !strings.Contains(c.Email, "@") || len(c.Email) > maxQualityGateEmail {
			errs = append(errs, field.Invalid(entryPath.Child("email"), c.Email, "not an email address"))
		}
	}
	return errs
}

// Executions are matched with a tag selector string ("k1=v1,k2=v2"), which
// drops a condition it cannot split instead of failing, and so would match
// more Executions than asked. Keys and values must not contain its separators.
func validateQualityGateTagKey(key string, path *field.Path) field.ErrorList {
	switch {
	case strings.TrimSpace(key) == "":
		return field.ErrorList{field.Required(path, "a tag key")}
	case strings.ContainsAny(key, ",="):
		return field.ErrorList{field.Invalid(path, key, "must not contain ',' or '='")}
	case len(key) > maxQualityGateTagKey:
		return field.ErrorList{field.TooLong(path, key, maxQualityGateTagKey)}
	}
	return nil
}

func validateQualityGateTagValue(value string, path *field.Path) field.ErrorList {
	switch {
	case value == "":
		return field.ErrorList{field.Required(path, "a tag value")}
	case strings.ContainsAny(value, ",="):
		return field.ErrorList{field.Invalid(path, value, "must not contain ',' or '='")}
	case len(value) > maxQualityGateTagValue:
		return field.ErrorList{field.TooLong(path, value, maxQualityGateTagValue)}
	}
	return nil
}
