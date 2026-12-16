package service

// dummyThoughtSignature is the placeholder signature value that upstreams
// accept as "skip signature validation". Thinking blocks carrying it are not
// genuine signed thinking and are filtered out on the Anthropic path.
// The value must stay identical to the historical
// antigravity.DummyThoughtSignature.
const dummyThoughtSignature = "skip_thought_signature_validator"
