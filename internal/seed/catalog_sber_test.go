package seed

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Каталог партнёра не должен содержать ничего выдуманного и ссылаться только на свои навыки и роли.
func TestSberCatalogIntegrity(t *testing.T) {
	raw, err := CatalogJSON("sber")
	if err != nil {
		t.Fatal(err)
	}
	var f seedFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Roles) != 36 || len(f.Vacancies) != 36 || len(f.Courses) < 600 {
		t.Fatalf("roles %d vacancies %d courses %d", len(f.Roles), len(f.Vacancies), len(f.Courses))
	}
	if len(f.Events) != 0 {
		t.Fatal("в выгрузке партнёра нет мероприятий — в каталоге их быть не должно")
	}
	skills := map[string]bool{}
	for _, s := range f.Skills {
		skills[s.ID] = true
	}
	roles := map[string]bool{}
	for _, r := range f.Roles {
		roles[r.ExternalID] = true
		if !strings.HasPrefix(r.ExternalID, "sber-r-") || len(r.Skills) < 3 || !strings.Contains(r.Description, "Сбер") {
			t.Fatalf("role %+v", r.ExternalID)
		}
		for _, s := range r.Skills {
			if !skills[s.Skill] || s.Level < 1 || s.Weight <= 0 {
				t.Fatalf("role %s skill %+v", r.ExternalID, s)
			}
		}
	}
	for _, v := range f.Vacancies {
		if !roles[v.RoleExternalID] || v.Company != "Сбер" || v.Level != "internship" || v.URL != "" || v.SalaryFrom != 0 {
			t.Fatalf("vacancy %+v", v.ExternalID)
		}
	}
	ids := map[string]bool{}
	for _, c := range f.Courses {
		if ids[c.ExternalID] {
			t.Fatalf("duplicate course id %s", c.ExternalID)
		}
		ids[c.ExternalID] = true
		if c.URL != "" || c.Price != 0 || c.Format != "online" {
			t.Fatalf("course %s has invented fields", c.ExternalID)
		}
		switch c.Kind {
		case "article", "video", "audio":
		default:
			t.Fatalf("course %s kind %q", c.ExternalID, c.Kind)
		}
		for _, s := range c.Skills {
			if !skills[s.Skill] {
				t.Fatalf("course %s skill %s", c.ExternalID, s.Skill)
			}
		}
	}
	if _, err := OfflineCatalogNamed("sber", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := CatalogJSON("other"); err == nil {
		t.Fatal("unknown catalog name must fail")
	}
}
