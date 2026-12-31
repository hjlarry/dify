package adapter

import (
	"errors"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sijms/go-ora/v2/configurations"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestOracleConnections(t *testing.T) {
	v := &Oracle{User: "tester", Password: "p&/?@+#%:$", DSN: "oracle:1521/FREEPDB1"}
	check := func(tls bool) {
		t.Helper()
		dsn, err := v.connectionString()
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := configurations.ParseConfig(dsn)
		if err != nil || cfg.ServiceName != "FREEPDB1" || cfg.UserID != v.User || cfg.Password != v.Password || len(cfg.Servers) != 1 || cfg.Servers[0].Addr != "oracle" || cfg.Servers[0].Port != 1521 || cfg.SSL != tls || !cfg.SSLVerify {
			t.Fatal("wrong Oracle connection settings", err)
		}
	}
	check(false)
	v.DSN = "//oracle/FREEPDB1"
	check(false)
	v.DSN = "tcps://oracle:1521/FREEPDB1"
	check(true)
	v.ConfigDir = t.TempDir()
	input := `# Independent services and multiple aliases
unused=(DESCRIPTION=(ADDRESS=(PROTOCOL=tcp)(HOST=other)(PORT=7000)))
DB_LOW, DB_MEDIUM =
 (DESCRIPTION=
   (ADDRESS=(PROTOCOL=TCP)(HOST=oracle)(PORT=1521))
   (CONNECT_DATA=(SERVICE_NAME=FREEPDB1)))
DB_HIGH=(description=(address=(protocol=tcps)(host=oracle)(port=1521))
  (connect_data=(service_name=FREEPDB1))(security=(ssl_server_dn_match=yes)))
bad=(descriptor=(protocol=tcp)`
	if err := os.WriteFile(filepath.Join(v.ConfigDir, "tnsnames.ora"), []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	v.DSN = "db_medium"
	check(false)
	v.DSN = "Db_HiGH"
	check(true)
	v.Autonomous = true
	if _, err := v.connectionString(); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
	v.WalletLocation = v.ConfigDir
	v.WalletPassword = "test+/&="
	conn, err := v.connectionString()
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(conn)
	if err != nil || u.Query().Get("WALLET") != v.ConfigDir || u.Query().Get("WALLET PASSWORD") != v.WalletPassword || u.Query().Get("SSL VERIFY") != "true" || !strings.Contains(u.Query().Get("connStr"), "ssl_server_dn_match=yes") {
		t.Fatal("wallet options", err)
	}
	for _, dsn := range []string{"db_low", "DB_HIGH_2", "bad", "oracle/FREEPDB1", "tcp://other:secret@oracle/db", "tcps://host/db?SSL+VERIFY=false", "(protocol=TCPS)(protocol=tcp)"} {
		v.DSN = dsn
		if _, err := v.connectionString(); !errors.Is(err, domain.ErrVectorRoute) {
			t.Errorf("accepted %q", dsn)
		}
	}
}

func TestOracleScope(t *testing.T) {
	v := &Oracle{User: "dify", Password: "unused", DSN: "localhost/FREEPDB1"}
	defer v.Close()
	k := domain.Index{Tenant: "tenant", Backend: "oracle", Dataset: "dataset", Collection: "Legacy_1"}
	table, err := v.open(k)
	if err != nil || table.name != "EMBEDDING_LEGACY_1" {
		t.Fatal(table, err)
	}
	for _, name := range []string{"", "legacy-old", "schema.table", "x y", "x'", strings.Repeat("a", 110), "测试"} {
		k.Collection = name
		if _, err := v.open(k); !errors.Is(err, domain.ErrVectorRoute) {
			t.Errorf("accepted collection %q", name)
		}
	}
	if _, err := oracleJSON([]float64{math.NaN()}); !errors.Is(err, domain.ErrEmbedding) {
		t.Fatal(err)
	}
}
