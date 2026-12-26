package scenario

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// RecordedCall is one captured handler call to turn into a step.
type RecordedCall struct {
	At      time.Time
	TraceID string
	Kind    string // call, property or connection
	Name    string // the function called, or the property or connection changed
	Args    []any  // a call's arguments, in order
	Status  string // ok or error
	// A property change's new value, and the value it changed from; nil when
	// the SDK didn't record it or redacted it. A connection's new address.
	Value *string
	From  *string
}

// Recording is a scenario written from captured calls.
type Recording struct {
	YAML      []byte
	Steps     int
	Variables map[string]string
}

// MinRecordedWait is the shortest gap between calls recorded as a wait.
const MinRecordedWait = 2 * time.Second

// volatileKey names parameters whose values are expected to change between
// runs: IDs, sessions, navigators, sequence numbers, timers and tokens.
var volatileKey = regexp.MustCompile(`(?i)(^|[_\-. ])(id|ids|uuid|guid|navid|nav_?id|navigator\w*|session\w*|seq|seq_?num|sequence|token|access_?token|timer\w*|nonce|cookie)$|[a-z]ID$|Id$`)

// volatileValue looks like a generated ID rather than a meaningful value.
var volatileValue = regexp.MustCompile(`(?i)^([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|[0-9a-f]{16,}|\d{9,}|[A-Za-z0-9+/_\-]{24,}={0,2})$`)

// Record writes a scenario from calls, oldest first. Values likely to change
// between runs become variables, with the recorded value as the default.
func Record(name string, calls []RecordedCall) (Recording, error) {
	sort.SliceStable(calls, func(i, j int) bool { return calls[i].At.Before(calls[j].At) })
	vars := newVarNamer()
	steps := startingValues(calls)
	for i, c := range calls {
		if i > 0 {
			if gap := c.At.Sub(calls[i-1].At).Round(time.Second); gap >= MinRecordedWait {
				steps = append(steps, mapping("wait", scalar(gap.String())))
			}
		}
		steps = append(steps, callStep(c, vars))
	}

	doc := mapping(
		"name", scalar(name),
		"description", scalar("Recorded by driverforge scenario record. Review the variables, and add the expectations that make it a test."),
	)
	if len(vars.values) > 0 {
		v := &yaml.Node{Kind: yaml.MappingNode}
		for _, n := range vars.order {
			v.Content = append(v.Content, scalar(n), quoted(vars.values[n]))
		}
		doc.Content = append(doc.Content, scalar("vars"), v)
		doc.Content[len(doc.Content)-2].HeadComment = "Values that are likely to change between runs. Override with --var name=value,\nor capture them from an earlier step's result."
	}
	doc.Content = append(doc.Content, scalar("steps"), &yaml.Node{Kind: yaml.SequenceNode, Content: steps})

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{doc}}); err != nil {
		return Recording{}, err
	}
	if err := enc.Close(); err != nil {
		return Recording{}, err
	}
	// What was written must be a scenario that parses.
	if _, err := Parse("recording", buf.Bytes()); err != nil {
		return Recording{}, fmt.Errorf("record: the recording doesn't validate: %w", err)
	}
	return Recording{YAML: buf.Bytes(), Steps: len(steps), Variables: vars.values}, nil
}

func callStep(c RecordedCall, vars *varNamer) *yaml.Node {
	var step *yaml.Node
	switch c.Kind {
	case "property":
		if c.Value != nil {
			v := *c.Value
			if volatileValue.MatchString(v) {
				v = "${" + vars.name(c.Name+"_value", v, true) + "}"
			}
			step = setStep(c.Name, v)
			break
		}
		value := vars.name(c.Name+"_value", "", false)
		step = setStep(c.Name, "${"+value+"}")
		step.HeadComment = "The new value of " + c.Name + " wasn't recorded: set " + value + " in vars."
	case "connection":
		address := ""
		if c.Value != nil {
			address = *c.Value
		}
		step = mapping("set", flow(mapping("connection", scalar(c.Name), "address", quoted(address))))
	default:
		call := mapping("function", scalar(c.Name))
		if len(c.Args) > 0 {
			args := flow(&yaml.Node{Kind: yaml.SequenceNode})
			for i, arg := range c.Args {
				args.Content = append(args.Content, argNode(arg, c.Name+"_arg"+strconv.Itoa(i+1), vars))
			}
			call.Content = append(call.Content, scalar("args"), args)
		}
		step = mapping("call", flow(call))
	}
	if c.Status == "error" {
		step.Content = append(step.Content, scalar("expect"), flow(mapping("status", scalar("error"))))
	}
	if c.TraceID != "" {
		step.HeadComment = strings.TrimSpace(step.HeadComment + "\nRecorded from " + c.TraceID)
	}
	return step
}

// argNode writes one argument as YAML. A text value that looks likely to
// change between runs, or sits under a key that does, becomes a variable
// named after its key (or after the function and position, at the top).
func argNode(v any, key string, vars *varNamer) *yaml.Node {
	switch v := v.(type) {
	case string:
		if volatileKey.MatchString(key) || volatileValue.MatchString(v) {
			v = "${" + vars.name(key, v, true) + "}"
		}
		return quoted(v)
	case float64:
		if v == float64(int64(v)) {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.FormatInt(int64(v), 10)}
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: strconv.FormatFloat(v, 'g', -1, 64)}
	case bool:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(v)}
	case []any:
		n := flow(&yaml.Node{Kind: yaml.SequenceNode})
		for _, item := range v {
			n.Content = append(n.Content, argNode(item, key, vars))
		}
		return n
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		n := flow(mapping())
		for _, k := range keys {
			n.Content = append(n.Content, scalar(k), argNode(v[k], k, vars))
		}
		return n
	}
	return quoted(fmt.Sprint(v))
}

func setStep(property, value string) *yaml.Node {
	return mapping("set", flow(mapping("property", scalar(property), "value", quoted(value))))
}

// startingValues sets each changed property back to the value it had when
// the recording began, so the steps replay from the same state. A property
// whose first change has no previous value is left as it is.
func startingValues(calls []RecordedCall) []*yaml.Node {
	var steps []*yaml.Node
	seen := map[string]bool{}
	for _, c := range calls {
		if c.Kind != "property" || seen[c.Name] {
			continue
		}
		seen[c.Name] = true
		if c.From == nil {
			continue
		}
		step := setStep(c.Name, *c.From)
		step.HeadComment = "Start " + c.Name + " from its value when the recording began."
		steps = append(steps, step)
	}
	return steps
}

// varNamer names variables after the parameter they came from. The same
// value always gets the same variable, so an ID that recurs stays linked.
type varNamer struct {
	byValue map[string]string
	values  map[string]string
	order   []string
}

func newVarNamer() *varNamer {
	return &varNamer{byValue: map[string]string{}, values: map[string]string{}}
}

var nonIdent = regexp.MustCompile(`[^a-z0-9]+`)

func (v *varNamer) name(key, value string, share bool) string {
	if share {
		if n, ok := v.byValue[value]; ok {
			return n
		}
	}
	base := strings.Trim(nonIdent.ReplaceAllString(strings.ToLower(key), "_"), "_")
	if base == "" || base[0] >= '0' && base[0] <= '9' {
		base = "v_" + base
	}
	n := base
	for i := 2; ; i++ {
		if _, taken := v.values[n]; !taken {
			break
		}
		n = base + "_" + strconv.Itoa(i)
	}
	v.values[n] = value
	v.order = append(v.order, n)
	if share {
		v.byValue[value] = n
	}
	return n
}

func scalar(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Value: s} }

// quoted is a value that must stay text however it reads: "30", "true".
func quoted(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s, Style: yaml.DoubleQuotedStyle}
}

func flow(n *yaml.Node) *yaml.Node {
	n.Style = yaml.FlowStyle
	return n
}

func mapping(kv ...any) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode}
	for i := 0; i+1 < len(kv); i += 2 {
		n.Content = append(n.Content, scalar(kv[i].(string)), kv[i+1].(*yaml.Node))
	}
	return n
}
