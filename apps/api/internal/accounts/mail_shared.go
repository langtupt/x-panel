package accounts

import (
	"context"
	"strings"

	"xpanel/apps/api/internal/apperr"
	"xpanel/apps/api/internal/mailrepo"
	"xpanel/apps/api/internal/users"
	"xpanel/pkg/validate"
)

// Providers a mail domain can be shared with.
const (
	SharedM365   = "m365"
	SharedGoogle = "google"
	SharedOther  = "other"

	googleMX = "smtp.google.com"
)

type MailSharedInput struct {
	Shared string `json:"shared"` // "" = every address is here
	Host   string `json:"shared_host"`
	MXHere bool   `json:"mx_here"`
}

// check cleans the input. Mail for addresses unknown here is handed to the
// host, so customers may only name the mail servers of the known providers.
func (in *MailSharedInput) check(actor *users.User, own string) error {
	in.Host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(in.Host)), ".")
	switch in.Shared {
	case "":
		in.Host, in.MXHere = "", true
		return nil
	case SharedGoogle:
		in.Host = googleMX
		return nil
	case SharedM365:
		if validate.Domain(in.Host) != nil || !strings.HasSuffix(in.Host, ".mail.protection.outlook.com") && !strings.HasSuffix(in.Host, ".mx.microsoft") {
			return apperr.Invalid("nhập máy chủ MX của Microsoft 365, dạng congty-com.mail.protection.outlook.com")
		}
		return nil
	case SharedOther:
		if actor.Role != users.RoleAdmin {
			return apperr.Forbidden("chỉ quản trị viên được chọn máy chủ thư khác")
		}
		if err := validate.Domain(in.Host); err != nil {
			return apperr.Invalid("%s", err.Error())
		}
		if in.Host == own {
			return apperr.Invalid("đây là chính máy chủ này, hãy nhập máy chủ thư bên kia")
		}
		return nil
	}
	return apperr.Invalid("nhà cung cấp không hợp lệ")
}

// SetMailShared chooses where the addresses are that do not exist here.
func (s *Service) SetMailShared(ctx context.Context, actor *users.User, id int64, in MailSharedInput) (*mailrepo.Domain, error) {
	_, owner, err := s.accessibleMailDomain(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if err := in.check(actor, s.mailHostname(ctx)); err != nil {
		return nil, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err := s.users.WithTx(tx).LockForUpdate(ctx, owner.ID); err != nil {
		return nil, err
	}
	if err := mailrepo.NewRepo(tx).SetShared(ctx, id, in.Shared, in.Host, in.MXHere); err != nil {
		return nil, err
	}
	if _, err := s.syncMail(ctx, tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		_, _ = s.syncMail(context.WithoutCancel(ctx), s.pool)
		return nil, err
	}
	return s.mail().Domain(ctx, id)
}

// mailPolicyDNS returns the MX, SPF and DMARC records of a mail domain.
func mailPolicyDNS(d *mailrepo.Domain, host string) []MailDNSRecord {
	mx := MailDNSRecord{Type: "MX", Name: d.Domain, Value: host, Priority: 10}
	// Mail of hosted domains leaves only through this server (local
	// processes cannot use them unauthenticated), DKIM-signed: receivers,
	// this server included, can reject anything else.
	from, policy := "mx a:"+host, "p=reject; adkim=r; aspf=r"
	if d.Shared != "" {
		// Quarantine, not reject: the provider signs with the domain's own
		// DKIM key only after the administrator has turned that on there.
		policy = "p=quarantine; adkim=r; aspf=r"
		if !d.MXHere {
			from, mx.Value = "a:"+host, d.SharedHost
			if d.Shared == SharedGoogle {
				mx.Priority = 1
			}
		}
		switch d.Shared {
		case SharedM365:
			from += " include:spf.protection.outlook.com"
		case SharedGoogle:
			from += " include:_spf.google.com"
		default:
			from += " a:" + d.SharedHost
		}
	}
	return []MailDNSRecord{mx,
		{Type: "TXT", Name: d.Domain, Value: "v=spf1 " + from + " -all"},
		{Type: "TXT", Name: "_dmarc." + d.Domain, Value: "v=DMARC1; " + policy + "; rua=mailto:postmaster@" + d.Domain},
	}
}
