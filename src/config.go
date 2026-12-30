package main

func defaultTestRunConfig() TestRunConfig {
	return TestRunConfig{
		Timeout: defaultTestTimeout,
	}
}

func (f *File) cfg() CompilerConfig {
	if f != nil && f.Config != nil {
		return *f.Config
	}
	return CompilerConfig{}
}

func (f *File) setCfg(c CompilerConfig) {
	if f == nil {
		return
	}
	cp := c
	f.Config = &cp
}

func (f *File) mutateCfg(fn func(*CompilerConfig)) {
	if f == nil || fn == nil {
		return
	}
	c := f.cfg()
	fn(&c)
	f.Config = &c
}
