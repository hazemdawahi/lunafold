package datasync

// calm does nothing on a Windows PC: a thread that reads in the background there gets hardly any memory too, for all it does.
func calm() (back func()) { return func() {} }
