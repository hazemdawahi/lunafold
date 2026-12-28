package agentstate_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The setup for all projects can name one of them, or have a copy of something in it.

const (
	installedList = "plugins/installed_plugins.json"
	knownList     = "plugins/known_marketplaces.json"
)

// plugin is an entry of the list of plugins, in a version of its marketplace's.
func plugin(c *computer, name, version, in string) string {
	plugin, market, _ := strings.Cut(name, "@")
	scope := `"scope":"user"`
	if in != "" {
		scope = `"scope":"project","projectPath":"` + inJSON(c.in(in)) + `"`
	}
	return fmt.Sprintf(`"%s":[{%s,"installPath":"%s","version":"%s"}]`, name, scope, inJSON(filepath.Join(c.cfg, "plugins", "cache", market, plugin, version)), version)
}

func market(name, source, at string) string {
	return fmt.Sprintf(`"%s":{"source":%s,"installLocation":"%s","lastUpdated":"2026-12-01T10:00:00.000Z"}`, name, source, inJSON(at))
}

func (c *computer) plugins(t *testing.T, markets []string, plugins ...string) {
	t.Helper()
	c.write(t, knownList, "{"+strings.Join(markets, ",")+"}")
	c.write(t, installedList, `{"version":2,"plugins":{`+strings.Join(plugins, ",")+"}}")
}

// A plugin can lie in a project. Claude Code copies its files out of there, and its lists say where they came from.
func TestThePluginsOfAKeptProject(t *testing.T) {
	for name, old := range map[string]bool{"all computers are new": false, "beside an older one": true} {
		t.Run(name, func(t *testing.T) {
			f, lap, st, store := keptFleet(t)
			if old {
				f.olderLaptop(t, otherID, "Old Mac", nil)
			}
			lap.keepRepo(t, store, "secretname")
			dir := func(rel string) string {
				return `{"source":"directory","path":"` + inJSON(lap.in(rel)) + `"}`
			}
			mine, beside := market("mine", dir("secretname/plugins"), lap.in("secretname/plugins")), market("beside", dir("open/plugins"), lap.in("open/plugins"))
			cloned := market("cloned", `{"source":"git","url":"file://`+inJSON(lap.in("secretname/.git"))+`"}`, filepath.Join(lap.cfg, "plugins", "marketplaces", "cloned"))
			ofMine, inIt, ofBeside := plugin(lap, "lint@mine", "1", ""), plugin(lap, "fmt@beside", "1", "secretname"), plugin(lap, "doc@beside", "1", "")
			lap.plugins(t, []string{mine, cloned, beside}, ofMine, inIt, ofBeside)
			lap.write(t, "settings.json", `{"model":"opus","enabledPlugins":{"lint@mine":true,"doc@beside":true,"x@unread":true},"extraKnownMarketplaces":{"unread":{"source":`+
				dir("secretname/more")+`},"beside":{"source":`+dir("open/plugins")+`}}}`)
			for _, p := range []string{"cache/mine/lint/1", "marketplaces/cloned/lint", "cache/beside/doc/1", "cache/nobody/old/1"} {
				lap.write(t, "plugins/"+p+"/SKILL.md", "the words of "+p+"\n")
			}
			stay := []string{"secretname", "@mine", "fmt@beside", "unread", "words of cache/mine", "words of marketplaces/cloned", "words of cache/nobody"}
			f.scans(t, lap)
			if got := lap.said(t, st, stay...); len(got) > 0 {
				t.Errorf("the hub heard of %q", got)
			}
			if got := lap.said(t, st, "doc@beside", "words of cache/beside"); len(got) != 2 {
				t.Errorf("of the plugin beside it the hub has only %q", got)
			}
			// The marketplace is taken away, and Claude Code leaves the copies for some days.
			lap.plugins(t, []string{cloned, beside}, inIt, ofBeside)
			f.scans(t, lap)
			if got := lap.said(t, st, stay...); len(got) > 0 {
				t.Errorf("without the marketplace the hub heard of %q", got)
			}
			lap.plugins(t, []string{mine, cloned, beside}, ofMine, inIt, ofBeside)
			f.scans(t, lap)
			lap.again(t, store)
			f.scans(t, lap)
			if got := lap.said(t, st, stay...); len(got) != len(stay) {
				t.Errorf("after Sync again the hub has only %q", got)
			}
		})
	}
}

// The click only stops: what the hub and the other computers have of the plugins stays as it is, and so does what is here.
func TestThePluginsThatTheHubHas(t *testing.T) {
	f, lap, st, store := keptFleet(t)
	mini := f.laptop(t, otherID, "mini", nil)
	source := func(c *computer) string {
		return market("mine", `{"source":"directory","path":"`+inJSON(c.in("known/plugins"))+`"}`, c.in("known/plugins"))
	}
	first, second := "plugins/cache/mine/lint/1/SKILL.md", "plugins/cache/mine/lint/2/SKILL.md"
	lap.plugins(t, []string{source(lap)}, plugin(lap, "lint@mine", "1", "known"))
	lap.write(t, first, "one\n")
	f.scans(t, lap, mini)
	if mini.read(t, first) != "one\n" || !strings.Contains(mini.read(t, installedList), `"lint@mine"`) {
		t.Fatal("the plugin did not come to the other computer")
	}
	lap.keep(t, store, "known", contract.KeepKept, at(0))
	now := plugin(lap, "lint@mine", "2", "known")
	lap.plugins(t, []string{source(lap)}, now)
	lap.write(t, second, "the new words\n")
	must(t, os.RemoveAll(filepath.Join(lap.cfg, "plugins", "cache", "mine", "lint", "1")))
	mini.write(t, "plugins/cache/mine/lint/3/SKILL.md", "from the mini\n")
	f.scans(t, lap, mini)
	f.scans(t, lap, mini)
	if got, ok := f.stored(t, "config/"+first); !ok || got != "one\n" {
		t.Errorf("the hub's copy is %q %v", got, ok)
	}
	if got, _ := f.stored(t, "config/"+installedList); !strings.Contains(got, `"lint@mine"`) || !strings.Contains(got, `"1"`) || strings.Contains(got, `"2"`) {
		t.Errorf("the hub's list is %s", got)
	}
	st.noKey(t, "the new words")
	if mini.read(t, first) != "one\n" {
		t.Error("the other computer lost its copy")
	}
	if got := lap.read(t, installedList); !strings.Contains(got, now) {
		t.Errorf("the list here is %s", got)
	}
	if lap.read(t, "plugins/cache/mine/lint/3/SKILL.md") != "" || lap.read(t, first) != "" {
		t.Error("files of the plugin came down")
	}
}

// A skill for all projects can be a link into one of them: what the link says names the project.
func TestALinkIntoAKeptProject(t *testing.T) {
	f, lap, _, store := keptFleet(t)
	lap.keepRepo(t, store, "secretname")
	inside, outside := lap.in("secretname/skills/deploy"), lap.in("open/skills/deploy")
	for _, dir := range []string{inside, outside} {
		writeFile(t, filepath.Join(dir, "SKILL.md"), "words\n")
	}
	skills, way := filepath.Join(lap.cfg, "skills"), filepath.Join(lap.home, "way")
	must(t, os.MkdirAll(skills, 0o700))
	relative, err := filepath.Rel(skills, inside)
	must(t, err)
	agentstate.MakeSymlink(t, lap.in("secretname"), way)
	for name, target := range map[string]string{"absolute": inside, "relative": relative, "round": filepath.Join(way, "skills", "deploy"), "open": outside,
		"nowhere": lap.in("secretname/gone")} {
		agentstate.MakeSymlink(t, target, filepath.Join(skills, name))
	}
	stored := func() (names []string) {
		for _, name := range []string{"absolute", "nowhere", "open", "relative", "round"} {
			if _, ok := f.storage.Entry(ns, "config/skills/"+name); ok {
				names = append(names, name)
			}
		}
		return names
	}
	free, all := []string{"open"}, []string{"absolute", "nowhere", "open", "relative", "round"}
	if runtime.GOOS == "windows" { // a link that names a drive never leaves a PC (state.md §8.1)
		free, all = nil, []string{"relative"}
	}
	f.scans(t, lap)
	if got := stored(); !slices.Equal(got, free) {
		t.Errorf("the hub has the links %q", got)
	}
	lap.again(t, store)
	f.scans(t, lap)
	if got := stored(); !slices.Equal(got, all) {
		t.Errorf("after Sync again the hub has the links %q", got)
	}
}
