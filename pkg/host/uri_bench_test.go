package host

import "testing"

const benchComplexVivariumURI = "vivarium://cages?grade=SPF&strain=C57BL/6J&sex=M&age_wk=8-10&status=!archived,!retired&weight_g>=22&weight_g<=30&sort=age_wk:asc,weight_g:desc&limit=30"

func BenchmarkParseWorkspaceURI(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := ParseWorkspaceURI(benchComplexVivariumURI); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMatchFilter(b *testing.B) {
	parsed, err := ParseWorkspaceURI(benchComplexVivariumURI)
	if err != nil {
		b.Fatal(err)
	}
	ageExpr := parsed.Filters["age_wk"]
	statusExpr := parsed.Filters["status"]
	weightExpr := parsed.Filters["weight_g"]

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ok := MatchFilter(9, ageExpr) &&
			MatchFilter("active", statusExpr) &&
			MatchFilter(25.4, weightExpr)
		if !ok {
			b.Fatal("expected match")
		}
	}
}
