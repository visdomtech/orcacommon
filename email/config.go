package email

import "github.com/visdomtech/orcacommon/appconfig"

// MailgunConfigFromReader populates a MailgunConfig from keys under prefix
// (for example "mailgun.endpoint") using r. It records the first read error
// on r; callers must check r.Err() after all materialization reads finish.
func MailgunConfigFromReader(r *appconfig.Reader, prefix string) MailgunConfig {
	return MailgunConfig{
		Endpoint: r.String(prefix + ".endpoint"),
		User:     r.String(prefix + ".user"),
		Password: r.String(prefix + ".password"),
		From:     r.String(prefix + ".from"),
	}
}
