package prompt

type Builder struct {
	custom string
}

func NewBuilder(customPrompt string) *Builder {
	return &Builder{custom: customPrompt}
}

// Build returns the system prompt for the agents: the custom one
// (~/.pigeon-claw/prompt.md) if set, else the built-in one.
func (b *Builder) Build() string {
	if b.custom != "" {
		return b.custom
	}
	return cliBasePrompt
}
