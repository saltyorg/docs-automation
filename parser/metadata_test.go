package parser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeRole writes a role's defaults/main.yml and, when meta is not empty, its
// meta/saltbox_role.yml, and returns the defaults path.
func writeRole(t *testing.T, role, defaults, meta string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "roles", role)
	if err := os.MkdirAll(filepath.Join(dir, "defaults"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "defaults", "main.yml")
	if err := os.WriteFile(path, []byte(defaults), 0o644); err != nil {
		t.Fatal(err)
	}
	if meta != "" {
		if err := os.MkdirAll(filepath.Join(dir, "meta"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, MetadataFile), []byte(meta), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func sectionVars(t *testing.T, role *RoleInfo, section string) []string {
	t.Helper()
	s := role.Sections[section]
	if s == nil {
		t.Fatalf("no section %q; have %v", section, role.SectionOrder)
	}
	names := make([]string, 0, len(s.Variables))
	for _, v := range s.Variables {
		names = append(names, v.Name+": "+v.RawValue)
	}
	return names
}

func assertLines(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestMetadataPlacement(t *testing.T) {
	path := writeRole(t, "immich", `---
################################
# Settings
################################

immich_role_postgres_deploy: true

################################
# Paths
################################

immich_role_paths_folders_list:
  - "{{ immich_role_paths_location }}"
`, `---
schema: 1
instances:
  single: "immich"
paths:
  folder: "{name}"
  location: "{appdata}/{folder}"
renamed_from:
  immich_role_paths_folder:
    - {name: "immich_folder"}
`)

	role, err := New("immich", "sandbox").ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The authored Paths section holds derived keys and stays skipped; the
	// metadata's Paths section replaces it.
	assertLines(t, role.SectionOrder, []string{"Basics", "Paths", "Settings"})
	assertLines(t, sectionVars(t, role, "Basics"), []string{"immich_name: immich"})
	assertLines(t, sectionVars(t, role, "Paths"), []string{
		`immich_role_paths_folder: "{{ immich_name }}"`,
		`immich_role_paths_location: "{{ server_appdata_path }}/{{ immich_role_paths_folder }}"`,
	})
	if role.HasInstances {
		t.Error("single-instance role reported instances")
	}
	if got := role.Sections["Paths"].Variables[0].Comment; got != "" {
		t.Errorf("single-instance folder comment = %q", got)
	}
	for _, v := range role.AllVariables {
		if v.Name == "immich_folder" {
			t.Error("an old renamed_from name is rendered")
		}
	}
	if got := len(role.AllVariables); got != 4 {
		t.Errorf("AllVariables has %d variables, want 4", got)
	}
}

func TestMetadataMultiInstance(t *testing.T) {
	path := writeRole(t, "sonarr", `---
################################
# Web
################################

sonarr_role_web_subdomain: "{{ sonarr_name }}"
`, `---
schema: 1
instances:
  multi: ["sonarr", "sonarr-4k"]
paths:
  folder: "{name}"
  location: "{appdata}/{folder}"
`)
	role, err := New("sonarr", "saltbox").ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	assertLines(t, role.SectionOrder, []string{"Basics", "Paths", "Web"})
	assertLines(t, sectionVars(t, role, "Basics"), []string{`sonarr_instances: ["sonarr", "sonarr-4k"]`})
	assertLines(t, sectionVars(t, role, "Paths"), []string{
		`sonarr_role_paths_folder: "{{ sonarr_name }}"`,
		`sonarr_role_paths_location: "{{ server_appdata_path }}/{{ sonarr_role_paths_folder }}"`,
	})
	if got := role.Sections["Paths"].Variables[0].Comment; !strings.HasPrefix(got, "Applies to every instance.") {
		t.Errorf("multi-instance folder comment = %q", got)
	}
	if !role.HasInstances || role.InstancesVar != "sonarr_instances" {
		t.Errorf("HasInstances=%v InstancesVar=%q", role.HasInstances, role.InstancesVar)
	}
	if role.AllVariables[0].Name != "sonarr_instances" {
		t.Errorf("first variable = %s", role.AllVariables[0].Name)
	}
}

func TestMetadataExistingBasicsAndNoSections(t *testing.T) {
	path := writeRole(t, "app", `---
################################
# Basics
################################

app_role_extra: true
`, "---\nschema: 1\ninstances:\n  single: \"app\"\n")
	role, err := New("app", "sandbox").ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	assertLines(t, sectionVars(t, role, "Basics"), []string{"app_name: app", "app_role_extra: true"})

	path = writeRole(t, "flat", "---\nflat_role_extra: true\n", "---\nschema: 1\ninstances:\n  single: \"flat\"\n")
	role, err = New("flat", "sandbox").ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(role.SectionOrder) != 0 {
		t.Errorf("a file without sections gained sections %v", role.SectionOrder)
	}
	if len(role.AllVariables) != 2 || role.AllVariables[0].Name != "flat_name" {
		t.Errorf("AllVariables = %+v", role.AllVariables)
	}
}

func TestMetadataQuotingAndSharedPaths(t *testing.T) {
	path := writeRole(t, "app", "---\n", `---
schema: 1
instances:
  single: "true"
paths:
  shared_with: "other"
`)
	meta, err := loadRoleMetadata("app", metadataPathFor(path))
	if err != nil {
		t.Fatal(err)
	}
	assertLines(t, meta.order, []string{"app_name", "app_role_paths_folder", "app_role_paths_location"})
	want := map[string]string{
		"app_name":                `"true"`,
		"app_role_paths_folder":   `"{{ lookup('role_var', '_paths_folder', role='other') }}"`,
		"app_role_paths_location": `"{{ lookup('role_var', '_paths_location', role='other') }}"`,
	}
	for name, value := range want {
		if meta.values[name] != value {
			t.Errorf("%s = %s, want %s", name, meta.values[name], value)
		}
	}
	if len(meta.rolePaths) != 0 {
		t.Errorf("shared_with paths are rendered: %v", meta.rolePaths)
	}

	path = writeRole(t, "lumen", "---\n", "---\nschema: 1\ninstances:\n  multi: []\npaths:\n  folder: \"media/{name}\"\n  location: \"{appdata}/{folder}\"\n")
	meta, err = loadRoleMetadata("lumen", metadataPathFor(path))
	if err != nil {
		t.Fatal(err)
	}
	if got := meta.values["lumen_instances"]; got != "[]" {
		t.Errorf("empty instances = %s", got)
	}
	if got := meta.values["lumen_role_paths_folder"]; got != `"media/{{ lumen_name }}"` {
		t.Errorf("folder = %s", got)
	}
}

func TestMetadataErrors(t *testing.T) {
	single := "---\nschema: 1\ninstances:\n  single: \"app\"\n"
	tests := []struct {
		name, defaults, meta, want string
	}{
		{"owned variable in defaults", "---\napp_name: app\n", single, "must not be defined in role defaults"},
		{"owned variable in skipped section", "---\n##########\n# Paths\n##########\napp_name: app\n", single, "must not be defined in role defaults"},
		{"unsupported schema", "---\n", "---\nschema: 2\ninstances:\n  single: \"app\"\n", "unsupported role metadata schema"},
		{"later schema with a new field", "---\n", "---\nschema: 2\ninstances:\n  single: \"app\"\nnewfield: x\n", "unsupported role metadata schema"},
		{"quoted schema", "---\n", "---\nschema: \"1\"\ninstances:\n  single: \"app\"\n", "unsupported role metadata schema"},
		{"no schema", "---\n", "---\ninstances:\n  single: \"app\"\n", "unsupported role metadata schema"},
		{"no instances", "---\n", "---\nschema: 1\n", "exactly one of single and multi"},
		{"folder placeholder", "---\n", single + "paths:\n  folder: \"{appdata}\"\n  location: \"{appdata}/x\"\n", "can't use {appdata}"},
		{"location placeholder", "---\n", single + "paths:\n  folder: \"x\"\n  location: \"{appdata}/{parent.name}\"\n", "can't use {parent.name}"},
		{"absolute folder", "---\n", single + "paths:\n  folder: \"/x\"\n  location: \"{appdata}/x\"\n", "must be relative"},
		{"location outside appdata", "---\n", single + "paths:\n  folder: \"x\"\n  location: \"/opt/x\"\n", "must start with {appdata}/"},
		{"folder only", "---\n", single + "paths:\n  folder: \"{name}\"\n", "both folder and location"},
		{"shared_with and folder", "---\n", single + "paths:\n  shared_with: \"o\"\n  folder: \"x\"\n", "replaces folder and location"},
		{"sidecars removed from schema 1", "---\n", single + "sidecars:\n  db: {}\n", "field sidecars not found"},
		{"retired in roles", "---\n", single + "retired: \"2027-03-01\"\n", "only allowed in roles_retired"},
		{"renamed_from without name", "---\n", single + "renamed_from:\n  app_role_x:\n    - {}\n", "each entry needs a name"},
		{"one-character instance", "---\n", "---\nschema: 1\ninstances:\n  multi: [\"a\"]\n", "not a valid container name"},
		{"instance with slash", "---\n", "---\nschema: 1\ninstances:\n  single: \"a/b\"\n", "not a valid container name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New("app", "sandbox").ParseFile(writeRole(t, "app", tt.defaults, tt.meta))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestNoMetadataLeavesParsingUnchanged(t *testing.T) {
	path := writeRole(t, "plain", `---
################################
# Basics
################################

plain_instances: ["plain"]
`, "")
	role, err := New("plain", "saltbox").ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	assertLines(t, sectionVars(t, role, "Basics"), []string{`plain_instances: ["plain"]`})
	if !role.HasInstances {
		t.Error("instances from defaults no longer detected")
	}
}
