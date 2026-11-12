package authn

import "slices"

// Admin sub-roles. Every admin has one or more; they only narrow what the admin role may do.
const (
	AdminSuper   = "super_admin"
	AdminFinance = "finance"
	AdminSupport = "support"
	AdminContent = "content"
	AdminOps     = "ops"
)

// AdminRoles lists the valid sub-roles in display order (matches the users.admin_roles SET).
var AdminRoles = []string{AdminSuper, AdminFinance, AdminSupport, AdminContent, AdminOps}

type Permission string

const (
	PermUsersRead         Permission = "users.read"
	PermUsersWrite        Permission = "users.write" // status & traveller/guide role of non-admin users
	PermAdminsManage      Permission = "admins.manage"
	PermGuidesRead        Permission = "guides.read"
	PermGuidesVerify      Permission = "guides.verify"
	PermGuidesCommission  Permission = "guides.commission"
	PermSchedulesRead     Permission = "schedules.read"
	PermSchedulesWrite    Permission = "schedules.write"
	PermBookingsRead      Permission = "bookings.read"
	PermBookingsCancel    Permission = "bookings.cancel"
	PermTripsRead         Permission = "trips.read"
	PermPaymentsRead      Permission = "payments.read"
	PermPaymentsWrite     Permission = "payments.write" // approve, reject, refund
	PermRefundsWrite      Permission = "refunds.write"
	PermPayoutsWrite      Permission = "payouts.write"
	PermRevenueRead       Permission = "revenue.read"
	PermBankAccountsWrite Permission = "bank_accounts.write"
	PermCatalogWrite      Permission = "catalog.write" // countries, destinations, tourist places, crowd
	PermVisaRead          Permission = "visa.read"
	PermVisaWrite         Permission = "visa.write"
	PermDocumentsRead     Permission = "documents.read"
	PermDocumentsReview   Permission = "documents.review"
	PermSupportChat       Permission = "support.chat"
	PermBroadcastsWrite   Permission = "broadcasts.write"
	PermSettingsWrite     Permission = "settings.write"
	PermAuditRead         Permission = "audit.read"
)

// AllPermissions is every permission, granted to super_admin.
var AllPermissions = []Permission{
	PermUsersRead, PermUsersWrite, PermAdminsManage, PermGuidesRead, PermGuidesVerify, PermGuidesCommission,
	PermSchedulesRead, PermSchedulesWrite, PermBookingsRead, PermBookingsCancel, PermTripsRead,
	PermPaymentsRead, PermPaymentsWrite, PermRefundsWrite, PermPayoutsWrite, PermRevenueRead, PermBankAccountsWrite,
	PermCatalogWrite, PermVisaRead, PermVisaWrite, PermDocumentsRead, PermDocumentsReview, PermSupportChat,
	PermBroadcastsWrite, PermSettingsWrite, PermAuditRead,
}

// RolePermissions is the sub-role matrix (docs/04-auth-security.md §3). Overview, system activity,
// settings read, notifications and the admin's own account need no permission.
var RolePermissions = map[string][]Permission{
	AdminSuper: AllPermissions,
	AdminFinance: {
		PermPaymentsRead, PermPaymentsWrite, PermRefundsWrite, PermPayoutsWrite, PermRevenueRead, PermBankAccountsWrite,
		PermGuidesRead, PermGuidesCommission, PermBookingsRead, PermUsersRead, PermSchedulesRead,
	},
	AdminSupport: {
		PermSupportChat, PermUsersRead, PermBookingsRead, PermPaymentsRead, PermDocumentsRead, PermDocumentsReview,
		PermGuidesRead, PermSchedulesRead, PermTripsRead,
	},
	AdminContent: {PermCatalogWrite, PermVisaRead, PermVisaWrite, PermSchedulesRead},
	AdminOps: {
		PermUsersRead, PermUsersWrite, PermGuidesRead, PermGuidesVerify, PermSchedulesRead, PermSchedulesWrite,
		PermBookingsRead, PermBookingsCancel, PermDocumentsRead, PermDocumentsReview, PermBroadcastsWrite, PermTripsRead,
	},
}

// ValidAdminRole reports whether r is a known admin sub-role.
func ValidAdminRole(r string) bool { return slices.Contains(AdminRoles, r) }

// PermissionsFor returns the union of permissions of the given sub-roles, in AllPermissions order.
func PermissionsFor(adminRoles []string) []Permission {
	have := map[Permission]bool{}
	for _, r := range adminRoles {
		for _, p := range RolePermissions[r] {
			have[p] = true
		}
	}
	out := []Permission{}
	for _, p := range AllPermissions {
		if have[p] {
			out = append(out, p)
		}
	}
	return out
}

// RolesWith lists the sub-roles granting perm, in AdminRoles order.
func RolesWith(perm Permission) []string {
	var out []string
	for _, r := range AdminRoles {
		if slices.Contains(RolePermissions[r], perm) {
			out = append(out, r)
		}
	}
	return out
}

// Can reports whether the principal is an admin holding perm through one of its sub-roles.
func (p Principal) Can(perm Permission) bool {
	if p.Role != RoleAdmin {
		return false
	}
	for _, r := range p.AdminRoles {
		if slices.Contains(RolePermissions[r], perm) {
			return true
		}
	}
	return false
}
