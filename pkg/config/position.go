package config

import (
	"bytes"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Problem est une erreur de configuration placée dans le texte : ligne et colonne
// comptées à partir de 1 (0 : place inconnue, ce qui ne devrait pas arriver).
type Problem struct {
	Line    int
	Column  int
	Field   string // chemin du champ (jobs[1].source), vide pour une erreur de syntaxe
	Message string
}

// String : « ligne 12, colonne 5 : jobs[1].source : … ».
func (p Problem) String() string {
	var b strings.Builder
	if p.Line > 0 {
		b.WriteString("ligne " + strconv.Itoa(p.Line))
		if p.Column > 0 {
			b.WriteString(", colonne " + strconv.Itoa(p.Column))
		}
		b.WriteString(" : ")
	}
	if p.Field != "" {
		b.WriteString(p.Field + " : ")
	}
	b.WriteString(p.Message)
	return b.String()
}

// Problems place dans data chaque erreur renvoyée par Parse(data, …). Les erreurs de
// champ (FieldError) portent déjà leur place ; les erreurs de lecture du YAML sont
// placées d'après la ligne qu'elles citent.
func Problems(data []byte, err error) []Problem {
	if err == nil {
		return nil
	}
	var verrs ValidationErrors
	if errors.As(err, &verrs) {
		out := make([]Problem, len(verrs))
		for i, fe := range verrs {
			out[i] = Problem{Line: fe.Line, Column: fe.Column, Field: fe.Field, Message: fe.Msg}
		}
		return out
	}
	var fe FieldError
	if errors.As(err, &fe) {
		return []Problem{{Line: fe.Line, Column: fe.Column, Field: fe.Field, Message: fe.Msg}}
	}
	var pe *parseError
	if errors.As(err, &pe) {
		return pe.problems
	}
	return []Problem{{Line: 1, Column: 1, Message: err.Error()}}
}

// parseError : configuration illisible (YAML mal formé, champ inconnu, type faux).
// Error() garde le texte d'avant ; problems place chaque erreur.
type parseError struct {
	err      error
	problems []Problem
}

func (e *parseError) Error() string { return e.err.Error() }
func (e *parseError) Unwrap() error { return e.err }

// lineRef : « line 12 » (yaml.v3) ou « ligne 12 » (UnmarshalYAML de ce paquet).
var (
	lineRef      = regexp.MustCompile(`\b(?:line|ligne) (\d+)\b`)
	unknownField = regexp.MustCompile(`field (\S+) not found in type`)
)

// readProblems place les erreurs de lecture : une par erreur de type (yaml.TypeError
// en regroupe plusieurs), sinon une seule.
func readProblems(data []byte, err error) []Problem {
	var msgs []string
	var te *yaml.TypeError
	if errors.As(err, &te) {
		msgs = te.Errors
	} else {
		msgs = []string{strings.TrimPrefix(err.Error(), "yaml: ")}
	}
	lines := bytes.Split(data, []byte("\n"))
	out := make([]Problem, 0, len(msgs))
	for _, m := range msgs {
		p := Problem{Line: 1, Column: 1, Message: m}
		if sub := lineRef.FindStringSubmatch(m); sub != nil {
			if n, err := strconv.Atoi(sub[1]); err == nil && n >= 1 {
				p.Line = n
				p.Column = 1
				if n <= len(lines) {
					text := string(bytes.TrimRight(lines[n-1], "\r"))
					p.Column = firstColumn(text)
					if f := unknownField.FindStringSubmatch(m); f != nil {
						if i := strings.Index(text, f[1]); i >= 0 {
							p.Column = runeColumn(text, i)
						}
					}
				}
			}
			// « line 12: … » ou « ligne 12 : … » en tête : la place est donnée à part.
			if loc := lineRef.FindStringIndex(m); loc != nil && loc[0] == 0 {
				p.Message = strings.TrimLeft(m[loc[1]:], " :")
			}
		}
		out = append(out, p)
	}
	return out
}

// firstColumn : colonne du premier caractère non blanc (1 pour une ligne vide).
func firstColumn(s string) int {
	for i, r := range s {
		if r != ' ' && r != '\t' {
			return runeColumn(s, i)
		}
	}
	return 1
}

// runeColumn : colonne (en caractères, à partir de 1) de l'octet i de s.
func runeColumn(s string, i int) int { return len([]rune(s[:i])) + 1 }

// documentLine : ligne du séparateur « --- » qui ouvre le n-ième document (n ≥ 2).
func documentLine(data []byte, n int) int {
	seen := 0
	if !bytes.HasPrefix(bytes.TrimLeft(data, " \t\r\n"), []byte("---")) {
		seen = 1 // premier document sans séparateur
	}
	for i, l := range bytes.Split(data, []byte("\n")) {
		if bytes.HasPrefix(l, []byte("---")) {
			seen++
			if seen == n {
				return i + 1
			}
		}
	}
	return 1
}

// locate renseigne Line et Column des erreurs de champ d'après le texte.
func locate(data []byte, err error) error {
	var verrs ValidationErrors
	if !errors.As(err, &verrs) {
		return err
	}
	var root yaml.Node
	if yaml.Unmarshal(data, &root) != nil {
		return err
	}
	for i := range verrs {
		verrs[i].Line, verrs[i].Column = fieldPosition(&root, verrs[i].Field)
	}
	return verrs
}

// FieldPosition : place, dans le texte data, du champ désigné par un chemin de
// FieldError (1:1 si le texte est illisible).
func FieldPosition(data []byte, field string) (line, column int) {
	var root yaml.Node
	if yaml.Unmarshal(data, &root) != nil {
		return 1, 1
	}
	return fieldPosition(&root, field)
}

// pathSegment : « jobs[1] » → jobs, [1].
var pathSegment = regexp.MustCompile(`^([^\[\]]*)((?:\[\d+\])*)$`)
var pathIndex = regexp.MustCompile(`\[(\d+)\]`)

// fieldPosition trouve la place du champ désigné par un chemin de FieldError
// (profile.bucket, jobs[1].guard.max_delete_ratio, schedule.days[2]…). Un champ
// absent est placé sur le plus proche parent présent : c'est là qu'il faut l'ajouter.
func fieldPosition(root *yaml.Node, path string) (int, int) {
	n := root
	if n.Kind == yaml.DocumentNode {
		if len(n.Content) == 0 {
			return 1, 1
		}
		n = n.Content[0]
	}
	line, col := n.Line, n.Column
	set := func(x *yaml.Node) { line, col = x.Line, x.Column }
	for _, seg := range strings.Split(path, ".") {
		m := pathSegment.FindStringSubmatch(seg)
		if m == nil {
			break
		}
		if m[1] != "" {
			n = deref(n)
			if n.Kind != yaml.MappingNode {
				return line, col
			}
			found := false
			for i := 0; i+1 < len(n.Content); i += 2 {
				if n.Content[i].Value == m[1] {
					key, val := n.Content[i], deref(n.Content[i+1])
					if val.Kind == yaml.ScalarNode && val.Value != "" {
						set(val)
					} else {
						set(key)
					}
					n, found = val, true
					break
				}
			}
			if !found {
				return line, col
			}
		}
		for _, idx := range pathIndex.FindAllStringSubmatch(m[2], -1) {
			k, _ := strconv.Atoi(idx[1])
			n = deref(n)
			if n.Kind != yaml.SequenceNode || k >= len(n.Content) {
				return line, col
			}
			n = deref(n.Content[k])
			set(n)
		}
	}
	return line, col
}

// deref suit un alias (*ancre) jusqu'au nœud désigné.
func deref(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	return n
}
