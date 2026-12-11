package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"

	"github.com/overfin/server/internal/config"
)

// Mail is where the panel reads and changes the SMTP server Overfin's emails
// go through.
type Mail interface {
	// Mail is the SMTP server's settings, whether it has a password, and
	// whether the configuration file sets them (then the panel can't).
	Mail() (m config.Mail, hasPassword, inFile bool)
	// SetMail tests (with an email to testTo) and applies new settings;
	// an empty host turns email off. Its error says what's wrong in plain
	// words.
	SetMail(ctx context.Context, m config.Mail, password, testTo string) (string, error)
	// MailTemplates lists Overfin's emails with whose templates write
	// them, in the default language, and the folder the operator's go in.
	MailTemplates() (list []MailTemplate, dir string)
	// SendSample sends one of them to an address, with a made-up code.
	SendSample(ctx context.Context, name, to string) error
}

// MailTemplate is one of Overfin's emails: whose templates write it, ""
// for Overfin's, else the operator's file's name.
type MailTemplate struct {
	Name string `json:"name"`
	HTML string `json:"html"`
	Text string `json:"text"`
}

type mailJSON struct {
	config.Mail
	HasPassword bool `json:"hasPassword"`
	InFile      bool `json:"inFile"`
}

func (p *Panel) mailTemplates(w http.ResponseWriter, r *http.Request, _ *session) {
	list, dir := p.Mail.MailTemplates()
	writeJSON(w, http.StatusOK, map[string]any{"emails": list, "dir": dir})
}

// senderAddress is the address of an email setting's sender ("Name
// <address>" or "address"): where test emails go, the panel's own login
// having no email of its own. "" when there's none.
func senderAddress(from string) string {
	a, err := mail.ParseAddress(from)
	if err != nil {
		return ""
	}
	return a.Address
}

// sendSample sends one email, as people get it, to the sender's own
// address.
func (p *Panel) sendSample(w http.ResponseWriter, r *http.Request, _ *session) {
	if !decode(w, r, &struct{}{}) {
		return
	}
	m, _, _ := p.Mail.Mail()
	to := senderAddress(m.From)
	if err := p.Mail.SendSample(r.Context(), r.PathValue("name"), to); err != nil {
		p.problemOr(w, "sending a sample email", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"summary": "Sent to " + to + ", the sender's address."})
}

func (p *Panel) mail(w http.ResponseWriter, r *http.Request, _ *session) {
	m, hasPassword, inFile := p.Mail.Mail()
	writeJSON(w, http.StatusOK, mailJSON{Mail: m, HasPassword: hasPassword, InFile: inFile})
}

// setMail sends the test email to the new settings' sender address.
func (p *Panel) setMail(w http.ResponseWriter, r *http.Request, _ *session) {
	var req struct {
		config.Mail
		Password string `json:"password"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		invalid(w, "not valid settings")
		return
	}
	summary, err := p.Mail.SetMail(r.Context(), req.Mail, req.Password, senderAddress(req.From))
	if err != nil {
		p.problemOr(w, "setting up email", err)
		return
	}
	m, hasPassword, inFile := p.Mail.Mail()
	writeJSON(w, http.StatusOK, map[string]any{"summary": summary, "mail": mailJSON{Mail: m, HasPassword: hasPassword, InFile: inFile}})
}

// problemOr answers a Problem as it says, any other failure as a logged
// 500: Go's text for an internal one isn't shown.
func (p *Panel) problemOr(w http.ResponseWriter, what string, err error) {
	var plain Problem
	if errors.As(err, &plain) {
		invalid(w, string(plain))
		return
	}
	p.fail(w, what, err)
}
