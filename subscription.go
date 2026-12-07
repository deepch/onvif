package onvif

// Subscription is an explicit pull-point event subscription.
//
// When it is built, the client creates, pulls, renews, and unsubscribes.
// A gap is visible after recovery. Connect does not subscribe. Relative
// termination that the device shortens switches to an absolute time. The
// HTTP client timeout is longer than the pull timeout.
type Subscription struct{}
