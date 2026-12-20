package agentstate

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The Mach-O rule of state.md §13.5: the four thin magics, and the universal magics only with an
// architecture count from 1 to 44 (a Java class file has its version there, 45 or more).
func TestMachOMagic(t *testing.T) {
	for _, c := range []struct {
		name string
		head []byte
		want bool
	}{
		{"32-bit big-endian", []byte{0xFE, 0xED, 0xFA, 0xCE, 0, 0, 0, 7}, true},
		{"64-bit big-endian", []byte{0xFE, 0xED, 0xFA, 0xCF, 0, 0, 0, 7}, true},
		{"32-bit little-endian", []byte{0xCE, 0xFA, 0xED, 0xFE, 7, 0, 0, 0}, true},
		{"64-bit little-endian (arm64, x86_64)", []byte{0xCF, 0xFA, 0xED, 0xFE, 0x0C, 0, 0, 1}, true},
		{"thin magic alone", []byte{0xCF, 0xFA, 0xED, 0xFE}, true},
		{"universal, 1 architecture", []byte{0xCA, 0xFE, 0xBA, 0xBE, 0, 0, 0, 1}, true},
		{"universal, 2 architectures", []byte{0xCA, 0xFE, 0xBA, 0xBE, 0, 0, 0, 2}, true},
		{"universal, 44 architectures", []byte{0xCA, 0xFE, 0xBA, 0xBE, 0, 0, 0, 44}, true},
		{"universal 64, 2 architectures", []byte{0xCA, 0xFE, 0xBA, 0xBF, 0, 0, 0, 2}, true},
		{"Java class file, version 45", []byte{0xCA, 0xFE, 0xBA, 0xBE, 0, 0, 0, 45}, false},
		{"Java class file, version 65", []byte{0xCA, 0xFE, 0xBA, 0xBE, 0, 0, 0, 65}, false},
		{"universal magic, count 0", []byte{0xCA, 0xFE, 0xBA, 0xBE, 0, 0, 0, 0}, false},
		{"universal magic alone", []byte{0xCA, 0xFE, 0xBA, 0xBE}, false},
		{"three bytes", []byte{0xCF, 0xFA, 0xED}, false},
		{"empty", nil, false},
		{"ELF", []byte{0x7F, 'E', 'L', 'F', 2, 1, 1, 0}, false},
		{"a script", []byte("#!/bin/sh\n"), false},
	} {
		if got := isMachO(c.head); got != c.want {
			t.Errorf("%s: isMachO = %v, want %v", c.name, got, c.want)
		}
	}
}

// The path rules name the outermost skipped folder; a cache name counts only as a folder, .git also
// as a file; the single config files and the other classes are never filtered.
func TestConfigPathRules(t *testing.T) {
	for lp, want := range map[string]string{
		"config/skills/pdf/SKILL.md":                           "",
		"config/skills/pdf/.git/objects/ab/cd":                 "git_dir config/skills/pdf/.git",
		"config/plugins/marketplaces/acme/.git":                "git_dir config/plugins/marketplaces/acme/.git",
		"config/skills/web/node_modules/left-pad/index.js":     "cache_dir config/skills/web/node_modules",
		"config/skills/web/node_modules/left-pad/.git/config":  "cache_dir config/skills/web/node_modules",
		"config/plugins/cache/p/1.0/scripts/__pycache__/a.pyc": "cache_dir config/plugins/cache/p/1.0/scripts/__pycache__",
		"config/skills/py/venv":                                "",
		"config/skills/venv/SKILL.md":                          "cache_dir config/skills/venv",
		"config/CLAUDE.md":                                     "",
		"config/settings.json":                                 "",
		"config/plugins/installed_plugins.json":                "",
		"tooling/machine-setup.sh":                             "",
		"agent-memory/.git/config":                             "",
		"config/skills":                                        "",
	} {
		got := ""
		if reason, at, ok := pathSkip(lp); ok {
			got = string(reason) + " " + at
		}
		if got != want {
			t.Errorf("%s: %q, want %q", lp, got, want)
		}
	}
	big := contract.Entry{Path: "config/skills/video/weights.bin", Kind: contract.EntryFile, Size: contract.ConfigFileMaxBytes + 1}
	if it, ok := entrySkip(big); !ok || it.Reason != contract.SkipTooLarge || it.Bytes == nil || *it.Bytes != big.Size {
		t.Errorf("a file over configFileMaxBytes: %+v, %v", it, ok)
	}
	big.Size = contract.ConfigFileMaxBytes
	if _, ok := entrySkip(big); ok {
		t.Error("a file of exactly configFileMaxBytes is skipped")
	}
	big.Path, big.Size = "config/CLAUDE.md", contract.ConfigFileMaxBytes+1
	if _, ok := entrySkip(big); ok {
		t.Error("a single config file is filtered by size")
	}
}
