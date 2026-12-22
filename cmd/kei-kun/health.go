package main

import (
	"maps"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/settings"
)

// problems are a group's stored problems (named group.key) as health shows them, each in state.
func (t fieldText) problems(state core.State, problems []core.FieldError) []core.Problem {
	return settings.HealthProblems(state, problems, func(group string) []settings.FieldInfo { return t.fields[group] })
}

// moduleInfo is what the host says of every module (host.Config.Modules): a feature module by its
// label in the modules group, with its settings group and its mode in running; a service that has a
// settings group by the group's title; the other core services by host.Services.
func moduleInfo(text fieldText, running map[string]core.Mode) map[string]core.ModuleInfo {
	infos := map[string]core.ModuleInfo{}
	maps.Copy(infos, host.Services())
	for _, name := range []string{access.Name, extindex.Name} {
		infos[name] = core.ModuleInfo{Label: text.titles[name], Group: name}
	}
	for name, mode := range running {
		infos[name] = core.ModuleInfo{Label: text.label(settings.ModulesGroup + "." + name), Group: text.groups[name], Mode: mode}
	}
	return infos
}
