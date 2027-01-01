package contract

func init() {
	for name, make := range map[string]func() any{
		"StartText": ctor[StartText](), "StopText": ctor[StopText](), "AnswerText": ctor[AnswerText](), "ReportText": ctor[ReportText](),
		"SignedAsk": ctor[SignedAsk](), "SignedAnswer": ctor[SignedAnswer](), "JobOrder": ctor[JobOrder](), "JobEndedSigned": ctor[JobEndedSignedMsg](),
	} {
		registry["job-signed/"+name] = make
	}
}
