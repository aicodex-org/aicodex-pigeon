// Package product defines the identities used to install and run Pigeon.
package product

const (
	ID          = "pigeon"
	Name        = "Pigeon"
	DisplayName = "联软信鸽"
	BundleID    = "com.leagsoft.pigeon"
	Scheme      = ID

	PackageName   = "aicodex-pigeon"
	MacBundleName = PackageName + ".app"

	DefaultGatewayPort = 9545
	DefaultGatewayAddr = "127.0.0.1:9545"
	DefaultWebPort     = 9550
	DefaultWebAddr     = "127.0.0.1:9550"
	GatewayAddrEnv     = "PIGEON_ADDR"
)
