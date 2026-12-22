package accounts

import (
	"context"

	"github.com/jackc/pgx/v5"

	"xpanel/apps/api/internal/apperr"
	"xpanel/apps/api/internal/users"
)

// publicMailDomains can belong to no customer. A website for one of them is
// harmless by itself, but it would entitle the account to host its mail, and
// this server would then deliver everything its other accounts send there to
// that customer.
var publicMailDomains = []string{
	"gmail.com", "googlemail.com", "google.com", "outlook.com", "outlook.com.vn", "hotmail.com", "live.com", "msn.com",
	"microsoft.com", "office365.com", "yahoo.com", "yahoo.com.vn", "ymail.com", "rocketmail.com", "aol.com", "icloud.com",
	"me.com", "mac.com", "apple.com", "proton.me", "protonmail.com", "pm.me", "zoho.com", "zohomail.com", "yandex.com",
	"yandex.ru", "mail.ru", "gmx.com", "gmx.net", "web.de", "mail.com", "fastmail.com", "tutanota.com", "qq.com", "163.com",
	"126.com", "facebook.com", "zalo.me", "viettel.com.vn", "vnn.vn", "fpt.vn",
}

// checkClaim refuses domain names the owner evidently does not control: public
// mail providers, and subdomains of a domain another account hosts here (whose
// cookies and mail they could reach). The administrator may still assign them,
// and a reseller may share a domain between its own customers.
func (s *Service) checkClaim(ctx context.Context, tx pgx.Tx, actor, owner *users.User, names []string) error {
	if actor.Role == users.RoleAdmin || len(names) == 0 {
		return nil
	}
	var bad string
	err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT n FROM unnest($1::text[]) n, unnest($2::text[]) p
		WHERE n = p OR right(n, length(p)+1) = '.'||p LIMIT 1), '')`, names, publicMailDomains).Scan(&bad)
	if err != nil {
		return err
	}
	if bad != "" {
		return apperr.Invalid("tên miền %s thuộc nhà cung cấp công cộng, không thể thêm vào tài khoản", bad)
	}
	err = tx.QueryRow(ctx, `SELECT COALESCE((SELECT n FROM unnest($1::text[]) n
		WHERE EXISTS (SELECT 1 FROM sites s, unnest(array_append(s.aliases, s.domain)) AS h(name)
			JOIN users u ON true
			WHERE u.id = s.user_id AND s.user_id <> $2
				AND NOT ($3 AND u.parent_id IS NOT DISTINCT FROM $4::bigint) AND right(n, length(h.name)+1) = '.'||h.name)
		-- a deeper domain of the account's own is fine
		AND NOT EXISTS (SELECT 1 FROM sites s, unnest(array_append(s.aliases, s.domain)) AS h(name)
			WHERE s.user_id = $2 AND right(n, length(h.name)+1) = '.'||h.name) LIMIT 1), '')`, names, owner.ID,
		actor.Role == users.RoleReseller, actor.ID).Scan(&bad)
	if err != nil {
		return err
	}
	if bad != "" {
		return apperr.Conflict("tên miền %s là tên miền con của website thuộc tài khoản khác; quản trị viên máy chủ mới thêm được", bad)
	}
	return nil
}
