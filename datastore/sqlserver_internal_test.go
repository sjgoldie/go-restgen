package datastore

import "testing"

func TestSQLServerConfig_EnablesGUIDConversion(t *testing.T) {
	dsns := []string{
		"sqlserver://user:pass@localhost:1433?database=testdb",
		"sqlserver://user:pass@localhost:1433?database=testdb&guid+conversion=false",
		"server=localhost;user id=user;password=pass;database=testdb",
	}
	for _, dsn := range dsns {
		cfg, err := sqlServerConfig(dsn)
		if err != nil {
			t.Fatalf("sqlServerConfig(%q): %v", dsn, err)
		}
		if !cfg.Encoding.GuidConversion {
			t.Errorf("sqlServerConfig(%q): GUID conversion must be on so uuid.UUID round-trips", dsn)
		}
		if cfg.Database != "testdb" {
			t.Errorf("sqlServerConfig(%q): database = %q", dsn, cfg.Database)
		}
	}
}

func TestSQLServerConfig_InvalidDSN(t *testing.T) {
	if _, err := sqlServerConfig("sqlserver://user:pass@localhost:notaport"); err == nil {
		t.Error("expected an error for an unparseable connection string")
	}
}
