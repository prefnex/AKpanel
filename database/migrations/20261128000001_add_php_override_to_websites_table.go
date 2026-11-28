package migrations

import (
	"github.com/goravel/framework/contracts/database/schema"
	"goravel/app/facades"
)

// M20261128000001AddPHPOverrideToWebsitesTable adds a per-site PHP version. Empty means
// the site follows its account's version (or the server default for root sites).
type M20261128000001AddPHPOverrideToWebsitesTable struct{}

func (r *M20261128000001AddPHPOverrideToWebsitesTable) Signature() string {
	return "20261128000001_add_php_override_to_websites_table"
}

func (r *M20261128000001AddPHPOverrideToWebsitesTable) Up() error {
	if !facades.Schema().HasTable("websites") || facades.Schema().HasColumn("websites", "php_override") {
		return nil
	}
	return facades.Schema().Table("websites", func(table schema.Blueprint) {
		table.String("php_override").Default("")
	})
}

func (r *M20261128000001AddPHPOverrideToWebsitesTable) Down() error {
	if !facades.Schema().HasTable("websites") {
		return nil
	}
	return facades.Schema().Table("websites", func(table schema.Blueprint) {
		table.DropColumn("php_override")
	})
}
