package contentbundle

import (
	"strings"
	"testing"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/faqs"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/tutorials"
)

func buildOf(t *testing.T, ts []tutorials.Version, fs []faqs.Version) Built {
	t.Helper()
	b, err := Build(FromVersions(ts, fs))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBundleCarriesRelationFieldsAsArrays(t *testing.T) {
	b := buildOf(t, []tutorials.Version{tv("tut_a", 1, tutorials.Published, "A")},
		[]faqs.Version{fv("faq_1", 1, faqs.Published, "Q")})
	for _, k := range []string{`"prerequisiteTutorialIds":[]`, `"tagIds":[]`, `"relatedTutorialIds":[]`} {
		if !strings.Contains(string(b.Body), k) {
			t.Fatalf("bundle lacks %s: %s", k, b.Body)
		}
	}
}

func TestEachRelationArrayChangesChecksum(t *testing.T) {
	base := buildOf(t, []tutorials.Version{tv("tut_a", 1, tutorials.Published, "A")},
		[]faqs.Version{fv("faq_1", 1, faqs.Published, "Q")})
	seen := map[string]string{base.Checksum: "base"}
	cases := map[string]func(*tutorials.Version, *faqs.Version){
		"prereq":  func(t *tutorials.Version, _ *faqs.Version) { t.PrerequisiteTutorialIDs = []string{"tut_b"} },
		"tutTag":  func(t *tutorials.Version, _ *faqs.Version) { t.TagIDs = []string{"tag_x"} },
		"related": func(_ *tutorials.Version, f *faqs.Version) { f.RelatedTutorialIDs = []string{"tut_a"} },
		"faqTag":  func(_ *tutorials.Version, f *faqs.Version) { f.TagIDs = []string{"tag_x"} },
	}
	for name, mut := range cases {
		t1, f1 := tv("tut_a", 1, tutorials.Published, "A"), fv("faq_1", 1, faqs.Published, "Q")
		mut(&t1, &f1)
		b := buildOf(t, []tutorials.Version{t1}, []faqs.Version{f1})
		if prev, dup := seen[b.Checksum]; dup {
			t.Fatalf("%s produced the same checksum as %s", name, prev)
		}
		seen[b.Checksum] = name
	}
}

func TestDraftRelationValuesStayOutOfBundle(t *testing.T) {
	d := tv("tut_a", 2, tutorials.Draft, "A")
	d.PrerequisiteTutorialIDs = []string{"tut_draftonly"}
	b := buildOf(t, []tutorials.Version{d, tv("tut_a", 1, tutorials.Published, "A")}, nil)
	if strings.Contains(string(b.Body), "tut_draftonly") {
		t.Fatal("draft value leaked into bundle")
	}
}
