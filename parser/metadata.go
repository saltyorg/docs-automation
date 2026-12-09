package parser

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// MetadataFile is the role metadata file, relative to a role directory.
const MetadataFile = "meta/saltbox_role.yml"

// metadataSchema is the only role metadata schema version this parser reads.
const metadataSchema = 1

var (
	metadataPlaceholderRe = regexp.MustCompile(`\{([a-z.]+)\}`)
	metadataInstanceRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]+$`)
)

// roleMetadata holds the variables a role's metadata file owns, in the order
// the Saltbox saltbox_role_defaults vars plugin derives them.
type roleMetadata struct {
	values map[string]string // variable name -> rendered YAML value
	order  []string
	// instanceVar is <role>_name for a single-instance role or
	// <role>_instances for a multi-instance role.
	instanceVar string
	multi       bool
	// rolePaths holds <role>_role_paths_folder and _location, when the role has
	// paths of its own (not shared_with another role).
	rolePaths []string
}

func (m *roleMetadata) add(name, value string) {
	m.values[name] = value
	m.order = append(m.order, name)
}

type metadataFile struct {
	Schema      *int                         `yaml:"schema"`
	Instances   *metadataInstances           `yaml:"instances"`
	Paths       *metadataPaths               `yaml:"paths"`
	RenamedFrom map[string][]metadataOldName `yaml:"renamed_from"`
	Retired     *string                      `yaml:"retired"`
}

type metadataInstances struct {
	Single *string   `yaml:"single"`
	Multi  *[]string `yaml:"multi"`
}

type metadataPaths struct {
	Folder     *string `yaml:"folder"`
	Location   *string `yaml:"location"`
	SharedWith *string `yaml:"shared_with"`
}

// metadataOldName is one renamed_from entry. Old names have no effect, so
// they are read only to reject a malformed file.
type metadataOldName struct {
	Name string `yaml:"name"`
}

// metadataPathFor returns the metadata file of the role whose defaults file is
// defaultsPath (roles/<role>/defaults/main.yml).
func metadataPathFor(defaultsPath string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(defaultsPath)), MetadataFile)
}

// loadRoleMetadata reads a role metadata file. It returns nil without error when
// the role has none. The variables and their values follow Saltbox's
// schema/saltbox_role.v1.md: each placeholder has one fixed Jinja translation.
// A file sb-docs can't read exactly fails the role, as it fails a Saltbox run.
func loadRoleMetadata(role, path string) (*roleMetadata, error) {
	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// schema is the first field read (schema/saltbox_role.v1.md): a later
	// schema may add fields this version's strict decode doesn't know.
	var head struct {
		Schema any `yaml:"schema"`
	}
	if err := yaml.Unmarshal(content, &head); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if version, ok := head.Schema.(int); !ok || version != metadataSchema {
		return nil, fmt.Errorf("%s: unsupported role metadata schema; sb-docs reads schema %d", path, metadataSchema)
	}
	var file metadataFile
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&file); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if file.Retired != nil {
		return nil, fmt.Errorf("%s: retired is only allowed in roles_retired/", path)
	}
	if file.Instances == nil || (file.Instances.Single == nil) == (file.Instances.Multi == nil) {
		return nil, fmt.Errorf("%s: instances must have exactly one of single and multi", path)
	}
	for key, names := range file.RenamedFrom {
		for _, old := range names {
			if old.Name == "" {
				return nil, fmt.Errorf("%s: renamed_from.%s: each entry needs a name", path, key)
			}
		}
	}

	meta := &roleMetadata{values: make(map[string]string)}
	if file.Instances.Single != nil {
		if err := checkInstanceName(*file.Instances.Single); err != nil {
			return nil, fmt.Errorf("%s: instances.single: %w", path, err)
		}
		meta.instanceVar = role + "_name"
		meta.add(meta.instanceVar, yamlScalar(*file.Instances.Single))
	} else {
		for _, name := range *file.Instances.Multi {
			if err := checkInstanceName(name); err != nil {
				return nil, fmt.Errorf("%s: instances.multi: %w", path, err)
			}
		}
		meta.instanceVar = role + "_instances"
		meta.multi = true
		meta.add(meta.instanceVar, yamlFlowList(*file.Instances.Multi))
	}

	if file.Paths != nil {
		if err := meta.addPaths(role, file.Paths); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	return meta, nil
}

func checkInstanceName(name string) error {
	if !metadataInstanceRe.MatchString(name) {
		return fmt.Errorf("%q is not a valid container name", name)
	}
	return nil
}

// addPaths adds the role's paths variables. Their values are double-quoted,
// as Saltbox writes every paths default.
func (m *roleMetadata) addPaths(role string, paths *metadataPaths) error {
	if paths.SharedWith != nil {
		if paths.Folder != nil || paths.Location != nil {
			return errors.New("paths.shared_with replaces folder and location")
		}
		owner := *paths.SharedWith
		m.add(role+"_role_paths_folder", doubleQuoted("{{ lookup('role_var', '_paths_folder', role='"+owner+"') }}"))
		m.add(role+"_role_paths_location", doubleQuoted("{{ lookup('role_var', '_paths_location', role='"+owner+"') }}"))
		// Not rendered: the role keeps its data in the owner's folder, so the
		// overrides that apply are the owner's.
		return nil
	}
	if paths.Folder == nil || paths.Location == nil {
		return errors.New("paths needs both folder and location, or shared_with alone")
	}
	if strings.HasPrefix(*paths.Folder, "/") {
		return fmt.Errorf("paths.folder %q must be relative", *paths.Folder)
	}
	if !strings.HasPrefix(*paths.Location, "{appdata}/") {
		return fmt.Errorf("paths.location %q must start with {appdata}/", *paths.Location)
	}
	name := "{{ " + role + "_name }}"
	folder, err := renderPlaceholders(*paths.Folder, map[string]string{"name": name})
	if err != nil {
		return fmt.Errorf("paths.folder: %w", err)
	}
	location, err := renderPlaceholders(*paths.Location, map[string]string{
		"appdata": "{{ server_appdata_path }}",
		"name":    name,
		"folder":  "{{ " + role + "_role_paths_folder }}",
	})
	if err != nil {
		return fmt.Errorf("paths.location: %w", err)
	}
	m.add(role+"_role_paths_folder", doubleQuoted(folder))
	m.add(role+"_role_paths_location", doubleQuoted(location))
	m.rolePaths = []string{role + "_role_paths_folder", role + "_role_paths_location"}
	return nil
}

// renderPlaceholders replaces each {placeholder} with its translation.
func renderPlaceholders(template string, translations map[string]string) (string, error) {
	var missing string
	rendered := metadataPlaceholderRe.ReplaceAllStringFunc(template, func(match string) string {
		key := match[1 : len(match)-1]
		value, ok := translations[key]
		if !ok && missing == "" {
			missing = match
		}
		return value
	})
	if missing != "" {
		return "", fmt.Errorf("%q can't use %s", template, missing)
	}
	return rendered, nil
}

// yamlScalar renders a string as it is written in role defaults: plain when
// YAML reads it back as the same string, otherwise double-quoted. Templates
// always start with "{", which YAML requires to be quoted.
func yamlScalar(value string) string {
	encoded, err := yaml.Marshal(value)
	if err == nil {
		plain := strings.TrimSuffix(string(encoded), "\n")
		if plain == value {
			return plain
		}
	}
	return doubleQuoted(value)
}

// yamlFlowList renders a list of names as a one-line flow sequence.
func yamlFlowList(values []string) string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = doubleQuoted(value)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func doubleQuoted(value string) string {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return strings.TrimSuffix(buf.String(), "\n")
}

// basicsSection holds a role's instance variable; pathsSection, right after
// it, holds the role's own paths variables.
const (
	basicsSection = "Basics"
	pathsSection  = "Paths"
)

// applyMetadata adds every variable the role's metadata owns to the parsed
// role. <role>_name or <role>_instances leads the Basics section, which becomes
// the first section, and the role's paths variables form the Paths section
// after it. A file without sections renders them first under General.
func applyMetadata(role *RoleInfo, meta *roleMetadata) {
	variable := func(name, section string) Variable {
		value := meta.values[name]
		return Variable{
			Name:       name,
			RawValue:   value,
			Section:    section,
			ValueLines: []string{value},
		}
	}

	lead := []Variable{variable(meta.instanceVar, basicsSection)}
	paths := make([]Variable, 0, len(meta.rolePaths))
	for _, name := range meta.rolePaths {
		v := variable(name, pathsSection)
		if meta.multi && strings.HasSuffix(name, "_role_paths_folder") {
			v.Comment = "Applies to every instance. To move one instance, set its paths_location."
		}
		paths = append(paths, v)
	}
	lead = append(lead, paths...)

	if len(role.SectionOrder) > 0 {
		front := []string{basicsSection}
		basics := role.Sections[basicsSection]
		if basics == nil {
			basics = newSection(basicsSection)
			role.Sections[basicsSection] = basics
		}
		basics.Variables = append([]Variable{lead[0]}, basics.Variables...)
		if len(paths) > 0 {
			// The parser skips authored sections named Paths, so this one is new.
			section := newSection(pathsSection)
			section.Variables = paths
			role.Sections[pathsSection] = section
			front = append(front, pathsSection)
		}
		rest := make([]string, 0, len(role.SectionOrder))
		for _, name := range role.SectionOrder {
			if name != basicsSection {
				rest = append(rest, name)
			}
		}
		role.SectionOrder = append(front, rest...)
	} else {
		for i := range lead {
			lead[i].Section = ""
		}
	}

	role.AllVariables = append(lead, role.AllVariables...)
	for _, v := range lead {
		setVariableFlags(role, v)
	}
}

func newSection(name string) *Section {
	return &Section{
		Name:            name,
		Variables:       []Variable{},
		Subsections:     make(map[string][]Variable),
		SubsectionOrder: []string{},
	}
}
