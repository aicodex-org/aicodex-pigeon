package product

import "strings"

const MagpieLinkScheme = "magpie"

// SharedLinkScheme accepts links the user explicitly imports, including
// links published for Magpie. Only Scheme is registered with the OS.
func SharedLinkScheme(scheme string) bool {
	return strings.EqualFold(scheme, Scheme) || strings.EqualFold(scheme, MagpieLinkScheme)
}
