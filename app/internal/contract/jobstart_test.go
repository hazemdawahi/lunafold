package contract

import (
	"slices"
	"testing"
)

func init() {
	registry["job-start/JobStartRequest"] = ctor[JobStartRequest]()
	registry["job-start/JobStartResult"] = ctor[JobStartResult]()
	registry["data-moves/DataMissing"] = ctor[DataMissing]()
	registry["stream/JobStartMsg"] = ctor[JobStartMsg]()
}

func TestJobStartWhysMatchSchema(t *testing.T) {
	var whys []string
	for _, w := range JobStartWhys {
		whys = append(whys, string(w))
	}
	if got := enumOf(t, schemas(t).def("job-start/JobStartWhy")); !slices.Equal(got, whys) {
		t.Errorf("JobStartWhys %v, schema %v", whys, got)
	}
}
