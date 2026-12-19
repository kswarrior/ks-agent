package skills

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"ks-agent/internal/apperr"
	"ks-agent/internal/config"
	"ks-agent/internal/model"
)

const maxSkillBytes = 200_000

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

type loaded struct {
	model.SkillInfo
	Content string
}

type Registry struct {
	cfg   *config.Config
	mu    sync.RWMutex
	cache map[string]loaded
}

func New(cfg *config.Config) *Registry {
	return &Registry{cfg: cfg, cache: map[string]loaded{}}
}

func (r *Registry) Discover() []model.SkillInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache = map[string]loaded{}
	for _, dir := range r.cfg.SkillsDirs {
		r.scan(dir)
	}
	return r.listLocked()
}

func (r *Registry) List() []model.SkillInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.cache) == 0 {
		r.mu.RUnlock()
		r.Discover()
		r.mu.RLock()
	}
	return r.listLocked()
}

func (r *Registry) listLocked() []model.SkillInfo {
	out := make([]model.SkillInfo, 0, len(r.cache))
	for _, item := range r.cache {
		out = append(out, item.SkillInfo)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (r *Registry) scan(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || entry.Name() == "README.md" {
			continue
		}
		full := filepath.Join(dir, entry.Name())
		var item *loaded
		if entry.IsDir() {
			for _, candidate := range []string{"SKILL.md", "skill.md", "index.md"} {
				file := filepath.Join(full, candidate)
				if st, err := os.Stat(file); err == nil && st.Mode().IsRegular() {
					item = r.read(file, entry.Name(), dir)
					break
				}
			}
		} else if strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			item = r.read(full, strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())), dir)
		}
		if item != nil {
			if _, exists := r.cache[item.Name]; !exists {
				r.cache[item.Name] = *item
			}
		}
	}
}

func (r *Registry) read(file, fallbackName, source string) *loaded {
	st, err := os.Stat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxSkillBytes {
		return nil
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	name, description, projects, body := parse(string(raw))
	if name == "" {
		name = strings.ToLower(fallbackName)
	}
	if !nameRE.MatchString(name) {
		return nil
	}
	if description == "" {
		description = firstLine(body)
	}
	if description == "" {
		description = "Skill " + name
	}
	if len(description) > 500 {
		description = description[:500]
	}
	if projects == nil {
		projects = []string{}
	}
	writable := isInside(r.cfg.SkillsDirs[0], file)
	return &loaded{
		SkillInfo: model.SkillInfo{
			Name: name, Description: description, Path: file, Source: source,
			Writable: writable, Projects: projects,
		},
		Content: strings.TrimSpace(body),
	}
}

func parse(raw string) (name, description string, projects []string, body string) {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	body = text
	if !strings.HasPrefix(text, "---\n") {
		return "", "", nil, body
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return "", "", nil, body
	}
	header := text[4 : 4+end]
	body = text[4+end+4:]
	body = strings.TrimPrefix(body, "\n")
	for _, line := range strings.Split(header, "\n") {
		colon := strings.Index(line, ":")
		if colon <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:colon]))
		value := strings.TrimSpace(line[colon+1:])
		value = strings.Trim(value, "\"'")
		switch key {
		case "name":
			name = strings.ToLower(value)
		case "description":
			description = value
		case "projects":
			projects = NormalizeProjects(value)
		}
	}
	return
}

func firstLine(body string) string {
	for _, line := range strings.Split(body, "\n") {
		text := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#"))
		if text != "" {
			if len(text) > 300 {
				text = text[:300]
			}
			return text
		}
	}
	return ""
}

func NormalizeProjects(value any) []string {
	var items []string
	switch v := value.(type) {
	case []string:
		items = v
	case []any:
		for _, item := range v {
			if text, ok := item.(string); ok {
				items = append(items, text)
			}
		}
	case string:
		items = strings.Split(v, ",")
	}
	out := []string{}
	for _, item := range items {
		text := strings.TrimSpace(strings.Trim(strings.TrimSpace(item), `[]"'`))
		if text == "" || strings.EqualFold(text, "all") || text == "*" {
			continue
		}
		if len(text) > 100 || strings.ContainsRune(text, 0) {
			continue
		}
		found := false
		for _, existing := range out {
			if existing == text {
				found = true
				break
			}
		}
		if !found {
			out = append(out, text)
		}
	}
	return out
}

func Enabled(projects []string, projectID string) bool {
	if len(projects) == 0 {
		return true
	}
	for _, p := range projects {
		if p == projectID {
			return true
		}
	}
	return false
}

func (r *Registry) ListForProject(projectID string) []model.SkillInfo {
	all := r.List()
	out := []model.SkillInfo{}
	for _, item := range all {
		if Enabled(item.Projects, projectID) {
			out = append(out, item)
		}
	}
	return out
}

func (r *Registry) Get(name string) (*model.SkillDetail, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	r.List()
	r.mu.RLock()
	defer r.mu.RUnlock()
	item, ok := r.cache[name]
	if !ok {
		return nil, apperr.NotFound("skill not found")
	}
	return &model.SkillDetail{SkillInfo: item.SkillInfo, Content: item.Content}, nil
}

type Input struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Content     string   `json:"content"`
	Projects    []string `json:"projects"`
}

func (r *Registry) Create(in Input, overwrite bool) (*model.SkillDetail, error) {
	name := strings.ToLower(strings.TrimSpace(in.Name))
	if !nameRE.MatchString(name) {
		return nil, apperr.BadRequest("skill name must match ^[a-z0-9][a-z0-9_-]{0,63}$")
	}
	if len(in.Content) > maxSkillBytes {
		return nil, apperr.BadRequest("skill instructions must be under 200000 characters")
	}
	if r.exists(name) {
		if !overwrite {
			return nil, apperr.Conflict("skill %q already exists", name)
		}
		return r.Update(name, in)
	}
	root := r.cfg.SkillsDirs[0]
	folder := filepath.Join(root, name)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return nil, apperr.BadRequest("cannot create skill: %v", err)
	}
	file := filepath.Join(folder, "SKILL.md")
	if err := writeSkill(file, name, in.Description, in.Content, NormalizeProjects(in.Projects)); err != nil {
		return nil, err
	}
	r.Discover()
	return r.Get(name)
}

func (r *Registry) Update(original string, in Input) (*model.SkillDetail, error) {
	original = strings.ToLower(strings.TrimSpace(original))
	item, err := r.Get(original)
	if err != nil {
		return nil, err
	}
	if !item.Writable {
		return nil, apperr.New(403, "skill is not stored in the writable skills root")
	}
	name := strings.ToLower(strings.TrimSpace(in.Name))
	if name == "" {
		name = original
	}
	if !nameRE.MatchString(name) {
		return nil, apperr.BadRequest("skill name must match ^[a-z0-9][a-z0-9_-]{0,63}$")
	}
	if name != original && r.exists(name) {
		return nil, apperr.Conflict("skill %q already exists", name)
	}
	description := strings.TrimSpace(in.Description)
	content := in.Content
	if description == "" {
		description = item.Description
	}
	if strings.TrimSpace(content) == "" {
		content = item.Content
	}
	projects := in.Projects
	if projects == nil {
		projects = item.Projects
	}
	projects = NormalizeProjects(projects)
	if len(in.Content) > maxSkillBytes {
		return nil, apperr.BadRequest("skill instructions must be under 200000 characters")
	}
	targetDir := filepath.Dir(item.Path)
	file := item.Path
	if name != original {
		targetDir = filepath.Join(r.cfg.SkillsDirs[0], name)
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			return nil, err
		}
		file = filepath.Join(targetDir, "SKILL.md")
	}
	if err := writeSkill(file, name, description, content, projects); err != nil {
		return nil, err
	}
	if name != original {
		_ = os.RemoveAll(filepath.Dir(item.Path))
	}
	r.Discover()
	return r.Get(name)
}

func (r *Registry) Delete(name string) error {
	item, err := r.Get(name)
	if err != nil {
		return err
	}
	if !item.Writable {
		return apperr.New(403, "skill is not stored in the writable skills root")
	}
	if err := os.RemoveAll(filepath.Dir(item.Path)); err != nil {
		return err
	}
	r.Discover()
	return nil
}

func (r *Registry) exists(name string) bool {
	r.List()
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.cache[name]
	return ok
}

func writeSkill(file, name, description, content string, projects []string) error {
	desc := strings.ReplaceAll(strings.TrimSpace(description), "\n", " ")
	desc = strings.ReplaceAll(desc, `"`, `'`)
	projectLine := "all"
	if len(projects) > 0 {
		projectLine = strings.Join(projects, ", ")
	}
	body := strings.TrimSpace(content)
	data := "---\nname: " + name + "\ndescription: \"" + desc + "\"\nprojects: " + projectLine + "\n---\n\n" + body + "\n"
	return os.WriteFile(file, []byte(data), 0o644)
}

func isInside(root, child string) bool {
	ar, _ := filepath.Abs(root)
	ac, _ := filepath.Abs(child)
	rel, err := filepath.Rel(ar, ac)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
