package cli

import (
	"fmt"
	"strconv"

	"github.com/driverforge/cli/internal/luaignore"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
)

// propertyRefs warns about Lua that names a property driver.xml doesn't
// declare: a read is nil, and an update does nothing.
func (x *xmlCheck) propertyRefs(declared map[string]bool) {
	for _, file := range x.program.files {
		if !file.owned() {
			continue
		}
		for _, ref := range file.analysis.PropertyRefs {
			if !declared[ref.Name] && !file.ignores.Use(ref.Line, luaignore.XML, ref.Name) {
				x.report.Warnings = append(x.report.Warnings, validationIssue{Code: "property_undeclared", File: file.relative, Line: ref.Line, Name: ref.Name,
					Message: fmt.Sprintf("property %q is referenced in code, but not declared in driver.xml", ref.Name)})
			}
		}
	}
}

// eventFires warns about Lua that fires an event neither driver.xml nor the Lua
// (C4:AddEvent) declares.
func (x *xmlCheck) eventFires(events []*driverxml.Node) {
	names, ids := map[string]bool{}, map[int]bool{}
	for _, event := range events {
		names[event.Value("name")] = true
		if id, err := strconv.Atoi(event.Value("id")); err == nil {
			ids[id] = true
		}
	}
	for _, file := range x.program.files {
		if file.analysis.DynamicAdds {
			return // events the Lua adds can't all be known
		}
		for _, added := range file.analysis.EventAdds {
			names[added.Name], ids[added.ID] = true, true
		}
	}
	for _, file := range x.program.files {
		if !file.owned() {
			continue
		}
		for _, fire := range file.analysis.EventFires {
			name, message := fire.Name, fmt.Sprintf("event %q is fired in code, but not declared in driver.xml", fire.Name)
			declared := names[fire.Name]
			if fire.HasID {
				name, message = strconv.Itoa(fire.ID), fmt.Sprintf("event id %d is fired in code, but not declared in driver.xml", fire.ID)
				declared = ids[fire.ID]
			}
			if !declared && !file.ignores.Use(fire.Line, luaignore.XML, name) {
				x.report.Warnings = append(x.report.Warnings, validationIssue{Code: "event_undeclared", File: file.relative, Line: fire.Line, Name: name,
					Message: message + " or added with C4:AddEvent"})
			}
		}
	}
}

// bindingUses warns about Lua that addresses a binding id driver.xml doesn't
// declare and the Lua doesn't create.
func (x *xmlCheck) bindingUses(declared map[int]bool) {
	for _, file := range x.program.files {
		if file.analysis.DynamicBindings {
			return // bindings the Lua creates can't all be known
		}
		for _, added := range file.analysis.BindingAdds {
			declared[added.ID] = true
		}
	}
	for _, file := range x.program.files {
		if !file.owned() {
			continue
		}
		for _, use := range file.analysis.BindingUses {
			id := strconv.Itoa(use.ID)
			if !declared[use.ID] && !file.ignores.Use(use.Line, luaignore.XML, id) {
				x.report.Warnings = append(x.report.Warnings, validationIssue{Code: "binding_undeclared", File: file.relative, Line: use.Line, Name: id,
					Message: fmt.Sprintf("C4:%s uses binding %d, but driver.xml declares no connection or proxy with that id and the code doesn't create one", use.Call, use.ID)})
			}
		}
	}
}

// handled warns about declarations the Lua doesn't handle yet.
func (x *xmlCheck) handled(actions, commands, conditionals []xmlName) {
	for _, action := range actions {
		if !x.program.handles(action.name) {
			x.warn("action_unhandled", action.line, action.name,
				"action command %q is not handled anywhere in the Lua (it arrives as LUA_ACTION with tParams.ACTION)", action.name)
		}
	}
	if len(commands) > 0 && !x.program.definesGlobal("ExecuteCommand") {
		x.warn("execute_command_missing", commands[0].line, "", "driver.xml declares commands but no Lua file defines ExecuteCommand")
	}
	for _, command := range commands {
		if !x.program.handles(command.name) {
			x.warn("command_unhandled", command.line, command.name,
				"command %q is not handled anywhere in the Lua (ExecuteCommand receives it by name)", command.name)
		}
	}
	for _, fn := range x.customSelects {
		if !x.program.definesGlobal(fn.name) && !x.program.mentions(fn.name) {
			x.warn("custom_select_undefined", fn.line, fn.name,
				"CUSTOM_SELECT:%s lists its choices from %s, which no Lua file defines", fn.name, fn.name)
		}
	}
	if len(conditionals) > 0 && !x.program.definesGlobal("TestCondition") {
		x.warn("test_condition_missing", conditionals[0].line, "", "driver.xml declares conditionals but no Lua file defines TestCondition")
	}
	for _, c := range conditionals {
		if !x.program.handles(c.name) {
			x.warn("conditional_unhandled", c.line, c.name,
				"conditional %q is not handled anywhere in the Lua (TestCondition receives it by name)", c.name)
		}
	}
}

// eventsFired warns about declared events the Lua never fires. It says
// nothing when the Lua fires an event it computes.
func (x *xmlCheck) eventsFired(events []*driverxml.Node) {
	ids := map[int]bool{}
	for _, file := range x.program.files {
		if file.analysis.DynamicFires {
			return
		}
		for _, fire := range file.analysis.EventFires {
			if fire.HasID {
				ids[fire.ID] = true
			}
		}
	}
	for _, event := range events {
		name := event.Value("name")
		id, err := strconv.Atoi(event.Value("id"))
		if name == "" || x.program.mentions(name) || err == nil && ids[id] {
			continue
		}
		x.warn("event_unfired", event.Line, name, "event %q is never fired in the Lua (C4:FireEvent or C4:FireEventByID)", name)
	}
}
