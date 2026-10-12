package llm

// prices are Groq's paid-tier dollars per million input and output tokens
// (groq.com/pricing, October 2026); FieldMedic itself runs on the free tier.
var prices = map[string][2]float64{
	"openai/gpt-oss-120b": {0.15, 0.75},
	"openai/gpt-oss-20b":  {0.10, 0.50},
}

// TokensPerMinute is Groq's free-tier limit for each model, input and output
// together (console.groq.com/docs/rate-limits).
const TokensPerMinute = 8_000

// Cost is what usage by model would cost, in dollars; ok is false when a model
// that was used has no known price.
func Cost(usage map[string]Usage) (dollars float64, ok bool) {
	for m, u := range usage {
		p, known := prices[m]
		if !known && u != (Usage{}) {
			return 0, false
		}
		dollars += (float64(u.Input)*p[0] + float64(u.Output)*p[1]) / 1e6
	}
	return dollars, true
}
