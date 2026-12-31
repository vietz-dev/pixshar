package pixshar

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestApprovedPrivateMetricsExposeReconciliationWithoutAlbumLabels(t *testing.T) {
	a, ctx, event := activePurchaseFixture(t)
	var before int64
	if err := a.DB.QueryRow(ctx, `SELECT count(*) FROM pixshar_album_purchase WHERE inventory_blocked AND purge_completed_at IS NULL`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET inventory_blocked=true WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(a.metricsHandler())
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.Get("http://pixshar-telemetry.localhost:" + port + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("metrics status %d, read error %v", response.StatusCode, err)
	}
	values := make(map[string]int64)
	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		value, err := strconv.ParseInt(fields[1], 10, 64)
		if err == nil {
			values[fields[0]] = value
		}
	}
	if got := values["pixshar_album_inventory_blocked"]; got != before+1 {
		t.Errorf("blocked inventory = %d, want %d", got, before+1)
	}
	if got := values["pixshar_metrics_database_up"]; got != 1 {
		t.Errorf("database metrics availability = %d, want 1", got)
	}
	if strings.Contains(string(body), event) {
		t.Error("metrics expose the album identifier")
	}
}
