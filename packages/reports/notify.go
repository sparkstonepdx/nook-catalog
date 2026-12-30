package main

// Telling you about a new problem, each way optional: an email through the bound email service (SMTP_URL) to
// NOTIFY_EMAIL, and a push through the bound notify service (NOTIFY_URL, ntfy).

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"mime"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"strings"
	"time"
)

const pushTimeout = 15 * time.Second

func (settings config) notify(problem Summary, report Report) {
	if settings.SMTPURL != "" && settings.NotifyEmail != "" && settings.NotifyFrom != "" {
		if err := settings.sendEmail(problem, report); err != nil {
			log.Printf("%s: email: %v", problem.App, err)
		}
	}
	if settings.PushURL != "" {
		if err := settings.push(problem, report); err != nil {
			log.Printf("%s: push: %v", problem.App, err)
		}
	}
}

func noticeTitle(problem Summary) string {
	if problem.Count > 1 {
		return "Back in " + problem.App
	}
	return "New error in " + problem.App
}

func noticeText(report Report) string {
	text := report.Message
	if report.Text != "" {
		text += "\n\"" + report.Text + "\""
	}
	return text
}

func (settings config) problemURL(problem Summary) string {
	if settings.URL == "" {
		return ""
	}
	return settings.URL + problemPath(problem)
}

func (settings config) sendEmail(problem Summary, report Report) error {
	relay, err := url.Parse(settings.SMTPURL)
	if err != nil || relay.Host == "" {
		return errors.New("SMTP_URL isn't a URL")
	}
	host, _, err := net.SplitHostPort(relay.Host)
	if err != nil {
		return err
	}
	var message bytes.Buffer
	fmt.Fprintf(&message, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n",
		settings.NotifyFrom, settings.NotifyEmail, mime.QEncoding.Encode("utf-8", noticeTitle(problem)), time.Now().Format(time.RFC1123Z))
	text := noticeText(report) + "\n\nVersion: " + report.Build + "\n" + settings.problemURL(problem) + "\n"
	message.WriteString(strings.ReplaceAll(text, "\n", "\r\n"))
	var login smtp.Auth
	if relay.User != nil {
		password, _ := relay.User.Password()
		login = smtp.PlainAuth("", relay.User.Username(), password, host)
	}
	return smtp.SendMail(relay.Host, login, settings.NotifyFrom, strings.Split(settings.NotifyEmail, ","), message.Bytes())
}

func (settings config) push(problem Summary, report Report) error {
	request, err := http.NewRequest(http.MethodPost, settings.PushURL, strings.NewReader(noticeText(report)))
	if err != nil {
		return err
	}
	request.Header.Set("Title", mime.QEncoding.Encode("utf-8", noticeTitle(problem)))
	request.Header.Set("Tags", "warning")
	if link := settings.problemURL(problem); link != "" {
		request.Header.Set("Click", link)
	}
	if settings.PushToken != "" {
		request.Header.Set("Authorization", "Bearer "+settings.PushToken)
	}
	response, err := (&http.Client{Timeout: pushTimeout}).Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("the notify service answered %s", response.Status)
	}
	return nil
}
