package cli

import (
	"fmt"
	"strconv"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
)

// validateXML checks driver.xml's properties, actions and static conditionals
// against each other and against the Lua that handles them.
func validateXML(xmlFile string, xml []byte, program *luaProgram, report *validationOut) error {
	decl, err := driverxml.ReadDeclarations(xml)
	if err != nil {
		return clierr.WithCode(clierr.Wrap(err, "invalid driver.xml", "check the XML syntax"), codeInvalidConfig)
	}
	declared := map[string]bool{}
	for _, property := range decl.Properties {
		if declared[property.Name] {
			report.addIssue(validationIssue{Code: "property_duplicate", File: xmlFile, Line: property.Line, Name: property.Name,
				Message: fmt.Sprintf("property %q is declared more than once", property.Name)})
		}
		declared[property.Name] = true
	}
	checkConditionalDeclarations(xmlFile, decl.Conditionals, report)
	program.reportParseErrors(report)
	if program.parseErr {
		// Handlers in a file that doesn't parse can't be seen, so matching
		// code to driver.xml would report them as missing.
		return nil
	}
	for _, file := range program.files {
		for _, ref := range file.analysis.PropertyRefs {
			if !ref.Ignored && !declared[ref.Name] && !file.sdk {
				report.addIssue(validationIssue{Code: "property_undeclared", File: file.relative, Line: ref.Line, Name: ref.Name,
					Message: fmt.Sprintf("property %q is not declared in driver.xml", ref.Name)})
			}
		}
	}
	for _, action := range decl.Actions {
		switch {
		case action.Command == "":
			report.addIssue(validationIssue{Code: "action_command_missing", File: xmlFile, Line: action.Line, Name: action.Name,
				Message: fmt.Sprintf("action %q has no command", action.Name)})
		case !program.handles(action.Command):
			report.addIssue(validationIssue{Code: "action_unhandled", File: xmlFile, Line: action.Line, Name: action.Command,
				Message: fmt.Sprintf("action command %q is not handled anywhere in the Lua (it arrives as LUA_ACTION with tParams.ACTION)", action.Command)})
		}
	}
	if len(decl.Conditionals) > 0 && !program.definesGlobal("TestCondition") {
		report.addIssue(validationIssue{Code: "test_condition_missing", File: xmlFile, Line: decl.Conditionals[0].Line,
			Message: "driver.xml declares conditionals but no Lua file defines TestCondition"})
	}
	for _, conditional := range decl.Conditionals {
		if conditional.Name != "" && !program.handles(conditional.Name) {
			report.addIssue(validationIssue{Code: "conditional_unhandled", File: xmlFile, Line: conditional.Line, Name: conditional.Name,
				Message: fmt.Sprintf("conditional %q is not handled anywhere in the Lua (TestCondition receives it by name)", conditional.Name)})
		}
	}
	return nil
}

func checkConditionalDeclarations(xmlFile string, conditionals []driverxml.Conditional, report *validationOut) {
	ids, names, sorts := map[string]bool{}, map[string]bool{}, map[int]string{}
	sorted := 0
	for _, c := range conditionals {
		issue := func(code, message string) {
			report.addIssue(validationIssue{Code: code, File: xmlFile, Line: c.Line, Name: c.Name, Message: message})
		}
		if c.Name == "" {
			issue("conditional_name_missing", "a conditional has no name")
		} else if names[c.Name] {
			issue("conditional_name_duplicate", fmt.Sprintf("conditional %q is declared more than once", c.Name))
		}
		names[c.Name] = true
		if ids[c.ID] && c.ID != "" {
			issue("conditional_id_duplicate", fmt.Sprintf("conditional id %s is used more than once", c.ID))
		}
		ids[c.ID] = true
		if !c.HasSort {
			continue
		}
		sorted++
		order, err := strconv.Atoi(c.SortOrder)
		switch {
		case err != nil || order < 0:
			issue("conditional_sort_order_invalid", fmt.Sprintf("conditional %q has sort_order %q; use a whole number from 0", c.Name, c.SortOrder))
		case sorts[order] != "":
			issue("conditional_sort_order_duplicate", fmt.Sprintf("conditionals %q and %q share sort_order %d, so their order in Composer is undefined", sorts[order], c.Name, order))
		default:
			sorts[order] = c.Name
		}
	}
	if sorted > 0 && sorted < len(conditionals) {
		report.Warnings = append(report.Warnings, validationIssue{Code: "conditional_sort_order_missing", File: xmlFile,
			Message: fmt.Sprintf("%d of %d conditionals have no sort_order, so Composer places them unpredictably among the sorted ones", len(conditionals)-sorted, len(conditionals))})
	}
}
