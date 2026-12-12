package semantic

import (
	"math"
	"sort"
	"strings"

	"github.com/pulse/career-assistant/internal/matching"
)

// lexQuery — разобранный запрос для лексической части гибридного балла и объяснений.
type lexQuery struct {
	stems    map[string]bool
	skills   map[string]bool
	concepts []string
}

func newLexQuery(cat *matching.Catalog, query string) lexQuery {
	q := lexQuery{stems: stemSet(query), skills: map[string]bool{}, concepts: Concepts(Tokens(query))}
	for _, id := range cat.FindSkillsInText(query) {
		q.skills[id] = true
	}
	return q
}

// score — доля слов запроса, найденных в документе, и совпавшие навыки;
// заполняет объяснение (совпавшие навыки и темы).
func (q lexQuery) score(cat *matching.Catalog, d *Doc, r *Result) float64 {
	r.MatchedSkills, r.MatchedTopics = []string{}, []string{}
	var stemHit float64
	for st := range q.stems {
		if d.stems[st] {
			stemHit++
		}
	}
	lex := 0.0
	if len(q.stems) > 0 {
		lex = math.Min(stemHit/math.Min(float64(len(q.stems)), 4), 1)
	}
	for _, sk := range d.Skills {
		if q.skills[sk] {
			r.MatchedSkills = append(r.MatchedSkills, cat.SkillName(sk))
		}
	}
	if len(q.skills) > 0 {
		lex = 0.5*lex + 0.5*math.Min(float64(len(r.MatchedSkills))/math.Min(float64(len(q.skills)), 3), 1)
	}
	if len(q.concepts) > 0 {
		for _, c := range q.concepts {
			if d.concepts[c] {
				r.MatchedTopics = append(r.MatchedTopics, ConceptLabel(c))
			}
		}
		// совпавшие темы дают частичное совпадение, даже если слова разные
		lex = 0.7*lex + 0.3*float64(len(r.MatchedTopics))/float64(len(q.concepts))
	}
	return lex
}

// LexicalSearch — поиск без эмбеддингов (по словам, навыкам и понятиям). Используется,
// когда семантический поиск выключен или провайдер эмбеддингов недоступен.
func LexicalSearch(cat *matching.Catalog, query string, opt SearchOptions) []Result {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	if opt.Limit <= 0 {
		opt.Limit = 10
	}
	kinds := toSet(opt.Kinds)
	if len(kinds) == 0 {
		kinds = toSet([]string{KindRole, KindCourse, KindEvent, KindVacancy})
	}
	q := newLexQuery(cat, query)
	var out []Result
	for _, d := range Documents(cat) {
		if !kinds[d.Kind] {
			continue
		}
		item := lookup(cat, d.Key)
		if item == nil || !formatOK(item, opt.Format) {
			continue
		}
		r := Result{Kind: d.Kind, ID: d.ID, Title: d.Title, Item: item}
		lex := q.score(cat, d, &r)
		if lex <= 0.1 {
			continue
		}
		r.Lexical, r.Score = round3(lex), round3(lex)
		out = append(out, r)
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Score > out[b].Score })
	if len(out) > opt.Limit {
		out = out[:opt.Limit]
	}
	return out
}
