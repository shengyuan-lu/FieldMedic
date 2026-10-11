package agent

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"fmt"
	"html/template"
	"strings"
	"time"
)

// ResendURL is Resend's send-email endpoint. Email goes over HTTPS because cloud
// providers commonly block outbound SMTP, as DigitalOcean does.
const ResendURL = "https://api.resend.com/emails"

// Email sends escalations through Resend's API, as HTML with a plain-text copy
// for clients that show only text.
type Email struct {
	Key       string // Resend API key
	From, To  string
	Dashboard string        // linked from the message; optional
	URL       string        // ResendURL if empty
	Backoff   time.Duration // as for Webhook
}

func (m Email) Send(ctx context.Context, e Escalation) error {
	subject, html, err := EscalationEmail(e, m.Dashboard)
	if err != nil {
		return err
	}
	msg := map[string]any{"from": m.From, "to": []string{m.To}, "subject": subject, "html": html, "text": escalationText(e, m.Dashboard)}
	return postJSON(ctx, cmp.Or(m.URL, ResendURL), m.Key, msg, m.Backoff)
}

// checkNames match the dashboard's.
var checkNames = map[string]string{"cpu": "CPU", "memory": "Memory", "disk": "Disk", "load": "Load", "swap": "Swap",
	"inodes": "Inodes", "oom": "OOM kills", "containers": "Containers"}

func checkName(check string) string { return cmp.Or(checkNames[check], check) }

// finding is one tool the model ran and what it saw.
type finding struct{ Tool, Output string }

// findings splits Evidence entries, "tool {args}:\noutput", for the email.
func findings(evidence []string) []finding {
	var out []finding
	for _, ev := range evidence {
		tool, output, _ := strings.Cut(ev, ":\n")
		out = append(out, finding{strings.TrimSuffix(tool, " {}"), output})
	}
	return out
}

//go:embed email.html
var emailHTML string

var emailTemplate = template.Must(template.New("email").Funcs(template.FuncMap{"inc": func(i int) int { return i + 1 }}).Parse(emailHTML))

// EscalationEmail is the email sent for e: its subject and HTML.
func EscalationEmail(e Escalation, dashboard string) (subject, html string, err error) {
	subject = fmt.Sprintf("FieldMedic: %s incident %d needs human attention", checkName(e.Check), e.Incident)
	data := struct {
		Escalation
		CheckName string
		Link      string
		Findings  []finding
	}{e, checkName(e.Check), "", findings(e.Evidence)}
	if dashboard != "" {
		data.Link = incidentURL(dashboard, e.Incident)
	}
	var b bytes.Buffer
	err = emailTemplate.Execute(&b, data)
	return subject, b.String(), err
}
