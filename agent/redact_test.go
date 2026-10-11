package agent

import "testing"

func TestRedact(t *testing.T) {
	for in, want := range map[string]string{
		`cmd="/srv/app --api-key=gsk_abcdEFGH12345678"`:             `cmd="/srv/app --api-key=[redacted]"`,
		`RESEND=re_H7bpD75L_FbB6KvUr8AY1NQ58to5htzbH sent`:          `RESEND=re_[redacted] sent`,
		`Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.abc.def`:        `Authorization: Bearer [redacted]`,
		`DB_PASSWORD=hunter2hunter2 next`:                           `DB_PASSWORD=[redacted] next`,
		`"client_secret": "abc123xyz"`:                              `"client_secret": "[redacted]"`,
		`postgres://app:s3cret@db:5432/orders`:                      `postgres://app:[redacted]@db:5432/orders`,
		`ghp_0123456789abcdefABCDEF and AKIAIOSFODNN7EXAMPLE`:       `ghp_[redacted] and AKIA[redacted]`,
		`pid=42 cpu=97% cmd="dnf makecache" store_events re_try ok`: `pid=42 cpu=97% cmd="dnf makecache" store_events re_try ok`,
		`GET /api/orders 200 14ms`:                                  `GET /api/orders 200 14ms`,
	} {
		if got := redact(in); got != want {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
	}
}
