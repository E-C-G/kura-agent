package confedit

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/E-C-G/kura-agent/pkg/config"
)

// --- motif d'exclusion ciblé ------------------------------------------------------

// ExcludePattern rend le motif --exclude qui écarte ce seul fichier du job : son
// chemin relatif à la source, barres « / », caractères spéciaux de fnmatch neutralisés
// ([*], [?], [[]). windows : chemins Windows (casse et sens des barres ignorés).
func ExcludePattern(source, path string, windows bool) (string, error) {
	norm := func(s string) string { return s }
	if windows {
		norm = func(s string) string { return strings.ReplaceAll(s, `\`, "/") }
	}
	src := strings.TrimRight(norm(source), "/")
	p := norm(path)
	prefix := src + "/"
	has := strings.HasPrefix(p, prefix)
	if windows {
		has = strings.HasPrefix(strings.ToLower(p), strings.ToLower(prefix))
	}
	if !has || len(p) == len(prefix) {
		return "", fmt.Errorf("%s n'est pas dans la source %s", path, source)
	}
	rel := p[len(prefix):]
	var b strings.Builder
	for _, r := range rel {
		switch r {
		case '*', '?', '[':
			b.WriteString("[" + string(r) + "]")
		default:
			b.WriteRune(r)
		}
	}
	return b.String(), nil
}

// --- insertion dans le texte ------------------------------------------------------

// ExcludeEdit : résultat d'AddExclude.
type ExcludeEdit struct {
	Text []byte
	Line int // ligne ajoutée (à partir de 1)
	// Anchor : nom de la liste ancrée modifiée (&nom), vide si la liste est propre au job.
	Anchor string
	// Shared : autres jobs qui reprennent cette liste (*nom) et reçoivent aussi le motif.
	Shared []string
}

// ErrAlreadyExcluded : le motif est déjà dans la liste.
var ErrAlreadyExcluded = errors.New("motif déjà présent dans les exclusions")

// AddExclude ajoute pattern aux exclusions du job jobID en ne touchant qu'une ligne du
// texte : à la fin de la liste exclude du job (de la liste ancrée qu'il reprend, le
// cas échéant), ou une clé exclude nouvelle à la fin du job. Commentaires, ordre et
// fins de ligne sont gardés. Le résultat est relu pour vérifier que le job exclut bien
// le motif.
func AddExclude(text []byte, jobID, pattern string) (ExcludeEdit, error) {
	var res ExcludeEdit
	var root yaml.Node
	if err := yaml.Unmarshal(text, &root); err != nil {
		return res, fmt.Errorf("configuration illisible : %w", err)
	}
	doc := docRoot(&root)
	jobs := mapValue(doc, "jobs")
	if jobs == nil || jobs.Kind != yaml.SequenceNode {
		return res, errors.New("pas de liste jobs")
	}
	var job *yaml.Node
	for _, j := range jobs.Content {
		if j = deref(j); j.Kind == yaml.MappingNode && scalar(mapValue(j, "id")) == jobID {
			job = j
			break
		}
	}
	if job == nil {
		return res, fmt.Errorf("job %q introuvable", jobID)
	}

	lines, crlf := splitKeep(string(text))
	quoted := quoteYAML(pattern)
	var insertAt int // index de ligne (0) après lequel insérer
	var newLine string

	key, val := mapEntry(job, "exclude")
	switch {
	case key == nil:
		// Pas de clé exclude : nouvelle clé, au niveau des autres clés du job.
		insertAt = lastLine(job) - 1
		indent := strings.Repeat(" ", job.Column-1)
		newLine = indent + "exclude:" + nl(crlf) + indent + "  - " + quoted
	default:
		list := val
		if val.Kind == yaml.AliasNode {
			list = deref(val)
		}
		if list.Kind != yaml.SequenceNode {
			return res, errors.New("exclude n'est pas une liste")
		}
		for _, it := range list.Content {
			if scalar(it) == pattern {
				return res, ErrAlreadyExcluded
			}
		}
		res.Anchor = list.Anchor
		if list.Style&yaml.FlowStyle != 0 {
			// [a, b] sur une ligne : le motif est ajouté avant le « ] » final.
			i := list.Line - 1
			if i >= len(lines) || strings.Count(lines[i], "[") != 1 || strings.Count(lines[i], "]") != 1 {
				return res, errors.New("liste exclude sur plusieurs lignes : à compléter à la main")
			}
			l := lines[i]
			close := strings.LastIndex(l, "]")
			before := strings.TrimRight(l[:close], " ")
			sep := ", "
			if strings.HasSuffix(before, "[") {
				sep = ""
			}
			lines[i] = before + sep + quoted + l[close:]
			res.Line = i + 1
			return finish(res, lines, crlf, jobID, pattern)
		}
		if len(list.Content) == 0 {
			return res, errors.New("liste exclude vide : à compléter à la main")
		}
		last := list.Content[len(list.Content)-1]
		i := last.Line - 1
		if i >= len(lines) || last.Column-1 > len(lines[i]) {
			return res, errors.New("liste exclude illisible")
		}
		// Même début de ligne que le dernier élément (« ␣␣␣␣␣␣- »).
		prefix := lines[i][:last.Column-1]
		if !strings.HasSuffix(strings.TrimRight(prefix, " "), "-") {
			return res, errors.New("élément d'exclude inattendu : à compléter à la main")
		}
		insertAt = lastLine(last) - 1
		newLine = prefix + quoted
	}
	if insertAt < 0 || insertAt >= len(lines) {
		return res, errors.New("position d'insertion introuvable")
	}
	lines = append(lines[:insertAt+1], append([]string{newLine}, lines[insertAt+1:]...)...)
	res.Line = insertAt + 2
	return finish(res, lines, crlf, jobID, pattern)
}

func finish(res ExcludeEdit, lines []string, crlf bool, jobID, pattern string) (ExcludeEdit, error) {
	out := []byte(strings.Join(lines, nl(crlf)))
	// Relecture : le job exclut bien le motif, et les autres jobs touchés sont nommés.
	cfg, err := config.Parse(out, config.LoadOptions{})
	if err != nil {
		var root yaml.Node
		if yaml.Unmarshal(out, &root) != nil {
			return res, fmt.Errorf("texte modifié illisible : %w", err)
		}
		// Le reste de la configuration peut avoir d'autres erreurs (en cours
		// d'édition) : seule la lecture YAML est exigée ici.
	} else if j := findJob(cfg, jobID); j == nil || !contains(j.Exclude, pattern) {
		return res, errors.New("relecture : le motif n'apparaît pas dans les exclusions du job")
	}
	if res.Anchor != "" {
		for id := range AnchorUsers(out)[res.Anchor] {
			if id != jobID {
				res.Shared = append(res.Shared, id)
			}
		}
		sort.Strings(res.Shared)
	}
	res.Text = out
	return res, nil
}

// --- ancres partagées ---------------------------------------------------------------

// AnchorUsers : pour chaque liste exclude ancrée (&nom), les jobs qui l'utilisent
// (celui qui la définit et ceux qui la reprennent par *nom).
func AnchorUsers(text []byte) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	var root yaml.Node
	if yaml.Unmarshal(text, &root) != nil {
		return out
	}
	jobs := mapValue(docRoot(&root), "jobs")
	if jobs == nil || jobs.Kind != yaml.SequenceNode {
		return out
	}
	for _, j := range jobs.Content {
		j = deref(j)
		if j.Kind != yaml.MappingNode {
			continue
		}
		_, v := mapEntry(j, "exclude")
		if v == nil {
			continue
		}
		name := v.Anchor
		if v.Kind == yaml.AliasNode && v.Alias != nil {
			name = v.Alias.Anchor
		}
		if name == "" {
			continue
		}
		if out[name] == nil {
			out[name] = map[string]bool{}
		}
		out[name][scalar(mapValue(j, "id"))] = true
	}
	return out
}

// SharedChanges : listes exclude ancrées, reprises par plusieurs jobs, dont le contenu
// change entre old et next. Un message par liste, pour prévenir avant d'appliquer.
func SharedChanges(old, next []byte) []string {
	before, after := anchorLists(old), anchorLists(next)
	users := AnchorUsers(next)
	var names []string
	for name, items := range after {
		if len(users[name]) < 2 {
			continue
		}
		if prev, ok := before[name]; ok && strings.Join(prev, "\x00") == strings.Join(items, "\x00") {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	var out []string
	for _, name := range names {
		var ids []string
		for id := range users[name] {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		out = append(out, fmt.Sprintf("la liste &%s change pour tous les jobs qui la reprennent (%s)", name, strings.Join(ids, ", ")))
	}
	return out
}

// anchorLists : contenu des listes exclude ancrées des jobs.
func anchorLists(text []byte) map[string][]string {
	out := map[string][]string{}
	var root yaml.Node
	if yaml.Unmarshal(text, &root) != nil {
		return out
	}
	jobs := mapValue(docRoot(&root), "jobs")
	if jobs == nil || jobs.Kind != yaml.SequenceNode {
		return out
	}
	for _, j := range jobs.Content {
		if j = deref(j); j.Kind != yaml.MappingNode {
			continue
		}
		if _, v := mapEntry(j, "exclude"); v != nil && v.Anchor != "" && v.Kind == yaml.SequenceNode {
			var items []string
			for _, it := range v.Content {
				items = append(items, scalar(it))
			}
			out[v.Anchor] = items
		}
	}
	return out
}

// --- outils YAML ----------------------------------------------------------------------

func docRoot(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		return n.Content[0]
	}
	return n
}

func deref(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	return n
}

func mapEntry(m *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	m = deref(m)
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

func mapValue(m *yaml.Node, key string) *yaml.Node {
	_, v := mapEntry(m, key)
	return deref(v)
}

func scalar(n *yaml.Node) string {
	if n = deref(n); n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

// lastLine : dernière ligne (à partir de 1) occupée par le nœud et ses descendants
// (hors alias, qui renvoient ailleurs).
func lastLine(n *yaml.Node) int {
	l := n.Line
	if n.Kind == yaml.AliasNode {
		return l
	}
	for _, c := range n.Content {
		if cl := lastLine(c); cl > l {
			l = cl
		}
	}
	return l
}

func quoteYAML(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func nl(crlf bool) string {
	if crlf {
		return "\r\n"
	}
	return "\n"
}

// splitKeep découpe en lignes et dit si le texte utilise « \r\n ».
func splitKeep(s string) ([]string, bool) {
	crlf := strings.Contains(s, "\r\n")
	if crlf {
		s = strings.ReplaceAll(s, "\r\n", "\n")
	}
	return strings.Split(s, "\n"), crlf
}

func findJob(c *config.Config, id string) *config.Job {
	for i := range c.Jobs {
		if c.Jobs[i].ID == id {
			return &c.Jobs[i]
		}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
