package apps

import (
	"errors"
	"slices"
	"testing"
)

const lsAfterUpgrade = `17  main      5432 online   postgres /var/lib/postgresql/17/main      /var/log/postgresql/postgresql-17-main.log
18  customers 5434 down     postgres /var/lib/postgresql/18/customers /var/log/postgresql/postgresql-18-customers.log
19  customers 5433 online   postgres /var/lib/postgresql/19/customers /var/log/postgresql/postgresql-19-customers.log
`

func TestCurrentClusterIsTheOneOnTheCustomersPort(t *testing.T) {
	list := parseClusters(lsAfterUpgrade)
	if len(list) != 2 {
		t.Fatalf("clusters: %+v", list)
	}
	if c, ok := currentCluster(list); !ok || c.Major != "19" || !c.Online {
		t.Errorf("current: %+v", c)
	}
	kept := keptClusters(list)
	if len(kept) != 1 || kept[0].Major != "18" || kept[0].Data != "/var/lib/postgresql/18/customers" {
		t.Errorf("kept: %+v", kept)
	}
	if _, ok := currentCluster(parseClusters("17 main 5432 online postgres /d /l\n")); ok {
		t.Error("the panel's own cluster taken for the customers'")
	}
}

// Data may be offered for deletion only when it is certain not to be in use.
func TestKeptClustersNeverIncludeDataInUse(t *testing.T) {
	for name, out := range map[string]string{
		"stopped server on the port": "18 customers 5433 down postgres /a /l\n",
		"nothing on the port":        "18 customers 5434 down postgres /a /l\n",
		"old one started by hand":    "18 customers 5434 online postgres /a /l\n19 customers 5433 online postgres /b /l\n",
	} {
		if kept := keptClusters(parseClusters(out)); len(kept) != 0 {
			t.Errorf("%s: %+v", name, kept)
		}
	}
}

func TestPGPackagesBringExtensions(t *testing.T) {
	got := pgPackages(`postgresql installed
postgresql-17 installed
postgresql-18 installed
postgresql-18-jit installed
postgresql-18-pgvector installed
postgresql-18-postgis-3 installed
postgresql-18-cron config-files
postgresql-18-dbgsym installed
postgresql-doc-18 installed
postgresql-client-18 installed
postgresql-client-common installed
postgresql-plpython3-18 installed
`, "18", "19")
	want := []string{"postgresql-19", "postgresql-19-jit", "postgresql-19-pgvector", "postgresql-19-postgis-3",
		"postgresql-client-19", "postgresql-plpython3-19"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
}

func TestPGNewerOffersNoDowngrade(t *testing.T) {
	cached := []string{"19", "18", "17", "16"}
	if got := pgNewer(cached, "18"); !slices.Equal(got, []string{"19", "18"}) {
		t.Errorf("got %v", got)
	}
	if !slices.Equal(cached, []string{"19", "18", "17", "16"}) {
		t.Errorf("cache changed: %v", cached)
	}
}

func TestPGSpaceNeededCoversACopy(t *testing.T) {
	for _, size := range []int64{0, 50 << 20, 100 << 30} {
		if n := pgSpaceNeeded(size); n < size+1<<30 {
			t.Errorf("%d: %d", size, n)
		}
	}
}

func TestPGUseDuringUpgrade(t *testing.T) {
	release, err := PGUse()
	if err != nil {
		t.Fatal(err)
	}
	nested, err := PGUse()
	if err != nil {
		t.Fatal(err)
	}
	nested()
	if pgLock.TryLock() {
		t.Fatal("upgrade started while a database was in use")
	}
	release()
	if err := waitPGLock(0); err != nil {
		t.Fatal(err)
	}
	if _, err := PGUse(); !errors.Is(err, ErrPGUpgrading) {
		t.Errorf("got %v", err)
	}
	pgLock.Unlock()
}

func TestParseExtensionsKeepsOnlyPlainNames(t *testing.T) {
	got := parseExtensions("shop_db", "hstore|shop_db\nuuid-ossp|shop_db\nx'; DROP|shop_db\nhstore|a'b\n\n")
	want := []pgExtension{{"shop_db", "hstore", "shop_db"}, {"shop_db", "uuid-ossp", "shop_db"}}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v", got)
	}
}
