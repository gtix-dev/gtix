package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// JSONFile adds the server to a JSON file, at the object under Keys ("mcpServers").
type JSONFile struct {
	Path  string
	Keys  []string
	Entry func(actor string) any // the server entry; StdioEntry() when nil
	New   map[string]any         // top-level keys a new file starts with ($schema)
}

func (j JSONFile) describe() string { return "`" + j.Path + "`" }
func (t Block) describe() string    { return "`" + t.Path + "`" }
func (y YAMLFile) describe() string { return "`" + y.Path + "`" }
func (c Command) describe() string {
	var w []string
	for _, a := range c.Args("<actor>")[:3] {
		if strings.ContainsAny(a, "{\"") {
			break
		}
		w = append(w, a)
	}
	return "`" + strings.Join(w, " ") + "`"
}

func (j JSONFile) step(e Env, actor string) Step {
	entry := j.Entry
	if entry == nil {
		entry = StdioEntry()
	}
	p := e.path(j.Path)
	return Step{What: "an MCP server entry in " + j.Path, path: p, do: e.guard(p, func(io.Writer) (string, error) {
		return mergeJSON(p, j.Keys, Name, entry(actor), j.New)
	})}
}

// StdioEntry is the common stdio server entry, with extra fields ("type", "stdio").
func StdioEntry(extra ...string) func(actor string) any {
	return func(actor string) any {
		m := map[string]any{"command": "gtix", "args": []string{"mcp"}, "env": map[string]string{"GTIX_ACTOR": actor}}
		for i := 0; i+1 < len(extra); i += 2 {
			m[extra[i]] = extra[i+1]
		}
		return m
	}
}

// Block appends a block of text (TOML tables, crushrc lines) at the end of a file, so the
// rest of the file and its comments stay as they are. Has tells an entry that is there
// already.
type Block struct {
	Path  string
	Block func(actor string) string
	Has   func(content string) bool
}

func (t Block) step(e Env, actor string) Step {
	p := e.path(t.Path)
	return Step{What: "an MCP server entry in " + t.Path, path: p, do: e.guard(p, func(io.Writer) (string, error) {
		return appendBlock(p, t.Block(actor), t.Has)
	})}
}

// Command runs the harness's own command to add the server.
type Command struct {
	Args func(actor string) []string // the program and its arguments
}

// Cmd is a Command from its words; "{actor}" in them becomes the agent's GTIX_ACTOR.
func Cmd(words ...string) Command {
	return Command{Args: func(actor string) []string {
		out := make([]string, len(words))
		for i, w := range words {
			out[i] = strings.ReplaceAll(w, "{actor}", actor)
		}
		return out
	}}
}

func (c Command) step(e Env, actor string) Step {
	args := c.Args(actor)
	line := strings.Join(args, " ")
	return Step{What: "an MCP server for you: " + line, do: func(out io.Writer) (string, error) {
		if err := e.Run(out, args[0], args[1:]...); err != nil {
			if len(args) > 1 && args[1] == "mcp" {
				return "", fmt.Errorf("%s: %w (a gtix entry may exist already: %s mcp list)", line, err, args[0])
			}
			return "", fmt.Errorf("%s: %w", line, err)
		}
		return "added", nil
	}}
}

// YAMLFile adds the server to a YAML file, at the mapping under Keys, editing the document
// tree so that comments and the order of what is there stay.
type YAMLFile struct {
	Path  string
	Keys  []string
	Entry func(actor string) any
}

func (y YAMLFile) step(e Env, actor string) Step {
	p := e.path(y.Path)
	return Step{What: "an MCP server entry in " + y.Path, path: p, do: e.guard(p, func(io.Writer) (string, error) {
		return mergeYAML(p, y.Keys, Name, y.Entry(actor))
	})}
}

func mergeYAML(path string, keys []string, name string, entry any) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	var doc yaml.Node
	if len(bytes.TrimSpace(data)) > 0 {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return "", fmt.Errorf("not YAML gtix can read, so it leaves it alone: %v", err)
		}
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	m := doc.Content[0]
	if m.Kind != yaml.MappingNode {
		return "", errors.New("the file is not a mapping, so gtix leaves it alone")
	}
	for _, k := range append(slices.Clone(keys), name) {
		var next *yaml.Node
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == k {
				next = m.Content[i+1]
			}
		}
		if k == name {
			if next != nil {
				return "has a gtix entry already, left as it is", nil
			}
			var v yaml.Node
			if err := v.Encode(entry); err != nil {
				return "", err
			}
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: k}, &v)
			break
		}
		if next == nil {
			next = &yaml.Node{Kind: yaml.MappingNode}
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: k}, next)
		}
		if next.Kind == yaml.ScalarNode && next.Tag == "!!null" { // "extensions:" with nothing yet
			next.Kind, next.Tag, next.Value, next.Style = yaml.MappingNode, "", "", 0
		}
		if next.Kind != yaml.MappingNode {
			return "", fmt.Errorf("%q is not a mapping, so gtix leaves it alone", k)
		}
		m = next
	}
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return "", err
	}
	how := "added"
	if len(bytes.TrimSpace(data)) == 0 {
		how = "created"
	}
	return how, writeKeepingMode(path, b.Bytes())
}

func skillStep(e Env, dir string) Step {
	p := filepath.Join(e.path(dir), Name, "SKILL.md")
	return Step{What: "the gtix skill in " + dir, path: p, do: e.guard(p, func(io.Writer) (string, error) {
		return writeSkill(p, e.Skill, e.SkillMarker)
	})}
}

// mergeJSON adds the entry under keys/name to a JSON file, creating what is missing. An
// entry that exists is left as it is, and so is the rest of the file; a file that is not
// plain JSON is not touched.
func mergeJSON(path string, keys []string, name string, entry any, fresh map[string]any) (string, error) {
	snippet := func() string {
		v := any(map[string]any{name: entry})
		for _, key := range slices.Backward(keys) {
			v = map[string]any{key: v}
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	root := newObject()
	empty := len(bytes.TrimSpace(data)) == 0
	if !empty {
		v, err := decodeOrdered(data)
		o, ok := v.(*object)
		if err != nil || !ok {
			return "", fmt.Errorf("not plain JSON (comments?), so gtix leaves it alone; add this yourself: %s", snippet())
		}
		root = o
	} else {
		for _, k := range slices.Sorted(maps.Keys(fresh)) {
			root.set(k, fresh[k])
		}
	}
	obj := root
	for _, k := range keys {
		v, ok := obj.get(k)
		if !ok || v == nil {
			next := newObject()
			obj.set(k, next)
			obj = next
			continue
		}
		next, isObj := v.(*object)
		if !isObj {
			return "", fmt.Errorf("%q is not an object, so gtix leaves it alone; add this yourself: %s", k, snippet())
		}
		obj = next
	}
	if _, ok := obj.get(name); ok {
		return "has a gtix entry already, left as it is", nil
	}
	obj.set(name, entry)
	out, err := marshalIndent(root)
	if err != nil {
		return "", err
	}
	how := "added"
	if empty {
		how = "created"
	}
	return how, writeKeepingMode(path, out)
}

// appendBlock adds a block at the end of a text file unless has finds it there.
func appendBlock(path, block string, has func(string) bool) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if has(string(data)) {
		return "has a gtix entry already, left as it is", nil
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return "created", writeKeepingMode(path, []byte(block))
	}
	return "added", writeKeepingMode(path, []byte(strings.TrimRight(string(data), "\n")+"\n\n"+block))
}

// writeSkill writes the skill, updates one gtix wrote earlier, and leaves a skill of the
// same name that somebody else wrote alone.
func writeSkill(path, text, marker string) (string, error) {
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "created", writeKeepingMode(path, []byte(text))
	case err != nil:
		return "", err
	case string(data) == text:
		return "up to date", nil
	case marker == "" || !strings.Contains(string(data), marker):
		return "a gtix skill not written by gtix is there, left as it is", nil
	}
	return "updated", writeKeepingMode(path, []byte(text))
}

func writeKeepingMode(path string, data []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real // a configuration kept elsewhere (dotfiles) stays a link to it
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// a new file renamed over the old one: a crash halfway leaves the old configuration, not an empty one
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".gtix-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // after the rename there is nothing left to remove
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
