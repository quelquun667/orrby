package entra

import "time"

// SecretWarnDays is how many days before its end the client secret is said
// to expire soon.
const SecretWarnDays = 30

// dateLayout is the form of secretExpiresOn.
const dateLayout = "2006-01-02"

// SecretExpiry is "" (no date, or more than 30 days left), "soon" (30
// days or less left) or "expired" (from 00:00 UTC of the day Entra shows).
// expiresOn is the date the administrator typed ("YYYY-MM-DD"), "" for
// none. Pure.
func SecretExpiry(now time.Time, expiresOn string) string {
	if expiresOn == "" {
		return ""
	}
	end, err := time.Parse(dateLayout, expiresOn)
	if err != nil {
		return ""
	}
	now = now.UTC()
	switch {
	case !now.Before(end):
		return "expired"
	case end.Sub(now) <= SecretWarnDays*24*time.Hour:
		return "soon"
	}
	return ""
}
