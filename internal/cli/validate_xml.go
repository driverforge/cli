package cli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/luaignore"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
)

// validateXML checks driver.xml against the DriverWorks XML guide and against
// the Lua. Malformed declarations are errors. The rest are warnings, because
// nothing crashes: a declaration the Lua doesn't handle yet (a driver is
// written one at a time), and a property, event or binding the Lua uses that
// driver.xml doesn't declare, which reads as nil or does nothing.
//
// Rules the guide states but shipped drivers break without harm are left
// out: connection id ranges per binding type, idautobind's range, the
// proxies qty and primary attributes.
func validateXML(xmlFile string, xml []byte, program *luaProgram, report *validationOut) error {
	root, err := driverxml.ParseTree(xml)
	if err != nil {
		return clierr.WithCode(clierr.Wrap(err, "invalid driver.xml", "check the XML syntax"), codeInvalidConfig)
	}
	x := &xmlCheck{file: xmlFile, report: report, program: program}
	config := root.Child("config")
	x.topLevel(root, config)
	properties := x.properties(firstNode(config.Child("properties"), root.Child("properties")))
	actions := x.actions(config.Child("actions"))
	commands := x.commands(config.Child("commands"))
	events := x.events(firstNode(root.Child("events"), config.Child("events")))
	conditionals := x.conditionals(firstNode(config.Child("conditionals"), root.Child("conditionals")))
	bindings := x.connections(root.Child("connections"), root.Child("proxies"))

	program.reportParseErrors(report)
	if program.parseErr {
		// Handlers in a file that doesn't parse can't be seen, so matching
		// code to driver.xml would report them as missing.
		return nil
	}
	x.propertyRefs(properties)
	x.eventFires(events)
	x.bindingUses(bindings)
	program.reportUnusedIgnores(luaignore.XML, report)

	x.handled(actions, commands, conditionals)
	x.eventsFired(events)
	return nil
}

// xmlCheck reports driver.xml findings against one file.
type xmlCheck struct {
	file    string
	report  *validationOut
	program *luaProgram
	// customSelects are the CUSTOM_SELECT functions params name, by line.
	customSelects []xmlName
}

// xmlName is a declared name and the line declaring it.
type xmlName struct {
	name string
	line int
}

func (x *xmlCheck) fail(code string, line int, name, format string, a ...any) {
	x.report.addIssue(validationIssue{Code: code, File: x.file, Line: line, Name: name, Message: fmt.Sprintf(format, a...)})
}

func (x *xmlCheck) warn(code string, line int, name, format string, a ...any) {
	x.report.Warnings = append(x.report.Warnings,
		validationIssue{Code: code, File: x.file, Line: line, Name: name, Message: fmt.Sprintf(format, a...)})
}

func firstNode(nodes ...*driverxml.Node) *driverxml.Node {
	for _, node := range nodes {
		if node != nil {
			return node
		}
	}
	return nil
}

func (x *xmlCheck) topLevel(root, config *driverxml.Node) {
	if control := root.Child("control"); control != nil && control.Text != "lua_gen" && control.Text != "av_gen" {
		x.fail("control_invalid", control.Line, control.Text, "<control> is %q; use lua_gen, or av_gen for an AV device", control.Text)
	}
	if driver := root.Child("driver"); driver != nil && driver.Text != "DriverWorks" {
		x.fail("driver_type_invalid", driver.Line, driver.Text, "<driver> is %q; a DriverWorks driver declares DriverWorks", driver.Text)
	}
	script := config.Child("script")
	if v, ok := script.Attr("encryption"); ok && v != "0" && v != "1" && v != "2" {
		x.fail("script_encryption_invalid", script.Line, v, "<script> encryption is %q; use 2 to encrypt, or 0 for none", v)
	}
	if v, ok := script.Attr("jit"); ok && v != "0" && v != "1" {
		x.fail("script_jit_invalid", script.Line, v, "<script> jit is %q; use 1 for LuaJIT, or 0 for Lua 5.1", v)
	}
}

// Value types the guide documents, as their driver.xml tokens.
var (
	propertyTypes = []string{"STRING", "LIST", "RANGED_INTEGER", "RANGED_FLOAT", "DYNAMIC_LIST", "DEVICE_SELECTOR",
		"COLOR_SELECTOR", "LINK", "LABEL", "SCROLL", "TRACK"}
	rangedTypes      = []string{"RANGED_INTEGER", "RANGED_FLOAT", "SCROLL", "TRACK"}
	itemTypes        = []string{"LIST", "DYNAMIC_LIST", "DEVICE_SELECTOR"}
	paramTypes       = append(slices.Clone(propertyTypes), "VARIABLE_SELECTOR")
	variableTypes    = []string{"boolean", "string", "number", "float", "device", "media", "user", "room"}
	conditionalTypes = []string{"SIMPLE", "BOOL", "NUMBER", "STRING", "LIST", "ROOM", "DEVICE"}
)

const customSelect = "CUSTOM_SELECT:"

func (x *xmlCheck) properties(node *driverxml.Node) map[string]bool {
	declared := map[string]bool{}
	for _, property := range node.All("property") {
		name := property.Value("name")
		switch {
		case name == "":
			x.fail("property_name_missing", property.Line, "", "a property has no name")
		case declared[name]:
			x.fail("property_duplicate", property.Line, name, "property %q is declared more than once", name)
		}
		declared[name] = true
		typ := strings.ToUpper(property.Value("type"))
		switch {
		case !property.Has("type"):
			x.fail("property_type_missing", property.Line, name, "property %q has no type", name)
			continue
		case !slices.Contains(propertyTypes, typ):
			x.fail("property_type_unknown", property.Child("type").Line, name, "property %q has type %q; use one of %s",
				name, property.Value("type"), strings.Join(propertyTypes, ", "))
			continue
		}
		x.valueRules("property", name, typ, property)
	}
	return declared
}

// valueRules checks the range, items and default of a property or a
// parameter against its type.
func (x *xmlCheck) valueRules(kind, name, typ string, node *driverxml.Node) {
	ranged := slices.Contains(rangedTypes, typ)
	hasRange := node.Has("minimum") || node.Has("maximum")
	switch {
	case ranged:
		min, max, ok := x.numericRange(kind, name, typ, node)
		if !ok || !node.Has("default") || node.Value("default") == "" {
			break
		}
		value, err := strconv.ParseFloat(node.Value("default"), 64)
		if err != nil || value < min || value > max {
			x.fail(kind+"_default_out_of_range", node.Child("default").Line, name,
				"%s %q defaults to %q, outside its range %s to %s", kind, name, node.Value("default"), node.Value("minimum"), node.Value("maximum"))
		}
	case hasRange:
		x.warn(kind+"_range_ignored", node.Line, name, "%s %q is %s, which ignores minimum and maximum", kind, name, typ)
	}
	items := node.Child("items").All("item")
	switch {
	case typ == "LIST" && len(items) == 0 && kind == "property":
		x.fail("property_items_missing", node.Line, name, "property %q is a LIST with no items", name)
	case typ == "LIST" && node.Value("default") != "":
		def := node.Value("default")
		if !slices.ContainsFunc(items, func(item *driverxml.Node) bool { return item.Text == def }) {
			x.fail(kind+"_default_not_item", node.Child("default").Line, name, "%s %q defaults to %q, which isn't one of its items", kind, name, def)
		}
	case node.Has("items") && !slices.Contains(itemTypes, typ):
		x.warn(kind+"_items_ignored", node.Child("items").Line, name, "%s %q is %s, which ignores items", kind, name, typ)
	}
}

// numericRange reads a ranged type's minimum and maximum, reporting them
// when they're missing, not numbers, or reversed.
func (x *xmlCheck) numericRange(kind, name, typ string, node *driverxml.Node) (float64, float64, bool) {
	min, minErr := strconv.ParseFloat(node.Value("minimum"), 64)
	max, maxErr := strconv.ParseFloat(node.Value("maximum"), 64)
	switch {
	case minErr != nil || maxErr != nil:
		x.fail(kind+"_range_invalid", node.Line, name, "%s %q is %s but has no numeric minimum and maximum", kind, name, typ)
	case min > max:
		x.fail(kind+"_range_invalid", node.Line, name, "%s %q has minimum %s above its maximum %s", kind, name, node.Value("minimum"), node.Value("maximum"))
	default:
		return min, max, true
	}
	return 0, 0, false
}

func (x *xmlCheck) actions(node *driverxml.Node) []xmlName {
	var commands []xmlName
	names, seen := map[string]bool{}, map[string]bool{}
	for _, action := range node.All("action") {
		name, command := action.Value("name"), action.Value("command")
		switch {
		case name == "":
			x.fail("action_name_missing", action.Line, "", "an action has no name")
		case names[name]:
			x.fail("action_name_duplicate", action.Line, name, "action %q is declared more than once", name)
		}
		names[name] = true
		switch {
		case command == "":
			x.fail("action_command_missing", action.Line, name, "action %q has no command", name)
		case seen[command]:
			x.fail("action_command_duplicate", action.Line, command, "action command %q is declared more than once, so its actions run the same code", command)
		default:
			commands = append(commands, xmlName{command, action.Line})
		}
		seen[command] = true
		x.params("action", firstNonEmpty(name, command), action)
	}
	return commands
}

func (x *xmlCheck) commands(node *driverxml.Node) []xmlName {
	var commands []xmlName
	names := map[string]bool{}
	for _, command := range node.All("command") {
		name := command.Value("name")
		switch {
		case name == "":
			x.fail("command_name_missing", command.Line, "", "a command has no name")
		case names[name]:
			x.fail("command_name_duplicate", command.Line, name, "command %q is declared more than once", name)
		default:
			commands = append(commands, xmlName{name, command.Line})
		}
		names[name] = true
		x.params("command", name, command)
	}
	return commands
}

// params checks an action's or command's parameters.
func (x *xmlCheck) params(kind, owner string, node *driverxml.Node) {
	for _, param := range node.Child("params").All("param") {
		name := param.Value("name")
		if name == "" {
			x.fail("param_name_missing", param.Line, owner, "a parameter of %s %q has no name", kind, owner)
			continue
		}
		raw := param.Value("type")
		typ := strings.ToUpper(raw)
		switch {
		case strings.HasPrefix(typ, customSelect):
			x.customSelects = append(x.customSelects, xmlName{raw[len(customSelect):], param.Child("type").Line})
		case !slices.Contains(paramTypes, typ):
			x.fail("param_type_unknown", param.Line, name, "parameter %q of %s %q has type %q; use one of %s, or CUSTOM_SELECT:<function>",
				name, kind, owner, raw, strings.Join(paramTypes, ", "))
		case typ == "VARIABLE_SELECTOR":
			if vt := param.Value("variabletype"); !slices.Contains(variableTypes, vt) {
				x.fail("param_variable_type_invalid", param.Line, name, "parameter %q is a VARIABLE_SELECTOR with variabletype %q; use one of %s",
					name, vt, strings.Join(variableTypes, ", "))
			}
		default:
			x.valueRules("param", name, typ, param)
		}
	}
}

func (x *xmlCheck) events(node *driverxml.Node) []*driverxml.Node {
	ids, names := map[string]bool{}, map[string]bool{}
	var events []*driverxml.Node
	for _, event := range node.All("event") {
		name, id := event.Value("name"), event.Value("id")
		switch {
		case name == "":
			x.fail("event_name_missing", event.Line, "", "an event has no name")
		case names[name]:
			x.fail("event_name_duplicate", event.Line, name, "event %q is declared more than once", name)
		}
		names[name] = true
		switch _, err := strconv.Atoi(id); {
		case !event.Has("id"):
			x.fail("event_id_missing", event.Line, name, "event %q has no id", name)
		case err != nil:
			x.fail("event_id_invalid", event.Line, name, "event %q has id %q; use a whole number", name, id)
		case ids[id]:
			x.fail("event_id_duplicate", event.Line, name, "event id %s is used more than once", id)
		}
		ids[id] = true
		if name != "" && !strings.Contains(event.Value("description"), "NAME") {
			x.warn("event_description_name_missing", event.Line, name,
				"event %q's description doesn't contain NAME, which Composer replaces with the device's room and name", name)
		}
		events = append(events, event)
	}
	return events
}

func (x *xmlCheck) conditionals(node *driverxml.Node) []xmlName {
	all := node.All("conditional")
	ids, names, sorts := map[string]bool{}, map[string]bool{}, map[int]string{}
	sorted := 0
	var handled []xmlName
	for _, c := range all {
		name, id := c.Value("name"), c.Value("id")
		fail := func(code, format string, a ...any) { x.fail(code, c.Line, name, format, a...) }
		switch {
		case name == "":
			fail("conditional_name_missing", "a conditional has no name")
		case names[name]:
			fail("conditional_name_duplicate", "conditional %q is declared more than once", name)
		default:
			handled = append(handled, xmlName{name, c.Line})
		}
		names[name] = true
		switch _, err := strconv.Atoi(id); {
		case !c.Has("id"):
			fail("conditional_id_missing", "conditional %q has no id", name)
		case err != nil:
			fail("conditional_id_invalid", "conditional %q has id %q; use a whole number", name, id)
		case ids[id]:
			fail("conditional_id_duplicate", "conditional id %s is used more than once", id)
		}
		ids[id] = true
		typ := strings.ToUpper(c.Value("type"))
		switch {
		case !c.Has("type"):
			fail("conditional_type_missing", "conditional %q has no type", name)
		case !slices.Contains(conditionalTypes, typ):
			fail("conditional_type_unknown", "conditional %q has type %q; use one of %s", name, c.Value("type"), strings.Join(conditionalTypes, ", "))
		case typ == "BOOL" && (!c.Has("true_text") || !c.Has("false_text")):
			fail("conditional_text_missing", "BOOL conditional %q needs true_text and false_text for Composer to show", name)
		case typ == "NUMBER":
			x.numericRange("conditional", name, typ, c)
		case typ == "LIST" && len(c.Child("items").All("item")) == 0:
			fail("conditional_items_missing", "conditional %q is a LIST with no items", name)
		}
		if name != "" && !strings.Contains(c.Value("description"), "NAME") {
			x.warn("conditional_description_name_missing", c.Line, name,
				"conditional %q's description doesn't contain NAME, which Composer replaces with the device's room and name", name)
		}
		if !c.Has("sort_order") {
			continue
		}
		sorted++
		order, err := strconv.Atoi(c.Value("sort_order"))
		switch {
		case err != nil || order < 0:
			fail("conditional_sort_order_invalid", "conditional %q has sort_order %q; use a whole number from 0", name, c.Value("sort_order"))
		case sorts[order] != "":
			fail("conditional_sort_order_duplicate", "conditionals %q and %q share sort_order %d, so their order in Composer is undefined", sorts[order], name, order)
		default:
			sorts[order] = name
		}
	}
	if sorted > 0 && sorted < len(all) {
		x.warn("conditional_sort_order_missing", 0, "",
			"%d of %d conditionals have no sort_order, so Composer places them unpredictably among the sorted ones", len(all)-sorted, len(all))
	}
	return handled
}

// connections checks <connections> and returns every binding id it and
// <proxies> declare.
func (x *xmlCheck) connections(connections, proxies *driverxml.Node) map[int]bool {
	bindings := map[int]bool{}
	for _, proxy := range proxies.All("proxy") {
		if id, err := strconv.Atoi(attr(proxy, "proxybindingid")); err == nil {
			bindings[id] = true
		}
	}
	seen := map[int]bool{}
	for _, connection := range connections.All("connection") {
		raw := connection.Value("id")
		label := firstNonEmpty(connection.Value("connectionname"), raw)
		id, err := strconv.Atoi(raw)
		switch {
		case !connection.Has("id"):
			x.fail("connection_id_missing", connection.Line, label, "connection %q has no id", label)
		case err != nil:
			x.fail("connection_id_invalid", connection.Line, label, "connection %q has id %q; use a whole number", label, raw)
		case seen[id]:
			x.warn("connection_id_duplicate", connection.Line, label, "connection id %d is used more than once", id)
		}
		if err == nil {
			bindings[id], seen[id] = true, true
		}
		if typ := connection.Child("type"); typ != nil {
			if n, err := strconv.Atoi(typ.Text); err != nil || n < 1 || n > 7 {
				x.fail("connection_type_invalid", typ.Line, label, "connection %q has type %q; use 1 (control), 2 (proxy), 3 (audio/video), 4 (network), 5 (video), 6 (audio) or 7 (room)", label, typ.Text)
			}
		}
		if facing := connection.Child("facing"); facing != nil {
			if n, err := strconv.Atoi(facing.Text); err != nil || n < 0 || n > 6 {
				x.fail("connection_facing_invalid", facing.Line, label, "connection %q has facing %q; use 0 to 6 (front, back, top, bottom, left, right, unknown)", label, facing.Text)
			}
		}
		for _, class := range connection.Child("classes").All("class") {
			for _, port := range class.Child("ports").All("port") {
				if n, err := strconv.Atoi(port.Value("number")); err != nil || n < 1 || n > 65535 {
					x.fail("port_number_invalid", port.Line, label, "connection %q has port %q; use 1 to 65535", label, port.Value("number"))
				}
			}
		}
	}
	return bindings
}

func attr(node *driverxml.Node, name string) string {
	value, _ := node.Attr(name)
	return value
}
