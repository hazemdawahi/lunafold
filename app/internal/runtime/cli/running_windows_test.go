package cli

import "github.com/hazemdawahi/lunafold/app/internal/jobs/store/storetest"

func init() { storetest.Main() } // before TestMain: this program is also the keeper of a test's jobs
