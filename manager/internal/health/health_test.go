package health

import "testing"

func TestParseSmartHealthy(t *testing.T) {
	d := ParseSmart("/dev/sda", []byte(`{"model_name":"WDC WD5000","serial_number":"X1","smart_status":{"passed":true},
	 "temperature":{"current":38},"power_on_time":{"hours":1200},
	 "ata_smart_attributes":{"table":[{"id":5,"raw":{"value":0}},{"id":197,"raw":{"value":0}},{"id":198,"raw":{"value":0}}]}}`))
	if !d.Passed || d.TempC != 38 || d.PowerOnHours != 1200 || d.Problem() {
		t.Fatalf("got %+v", d)
	}
}

func TestParseSmartFailing(t *testing.T) {
	d := ParseSmart("/dev/sda", []byte(`{"model_name":"Old","smart_status":{"passed":true},
	 "ata_smart_attributes":{"table":[{"id":5,"raw":{"value":8}},{"id":197,"raw":{"value":2}}]}}`))
	if !d.Problem() || d.Reallocated != 8 || d.Pending != 2 {
		t.Fatalf("got %+v", d)
	}
}

func TestParseSmartUnavailable(t *testing.T) {
	d := ParseSmart("/dev/sdb", []byte(`{"smartctl":{"messages":[{"string":"Unknown USB bridge"}]}}`))
	if d.Error == "" || d.Problem() {
		t.Fatalf("got %+v", d)
	}
}
