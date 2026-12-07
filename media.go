package onvif

// Media is the facade over Media2 or Media.
//
// When it is built, Media2 is used when GetServices lists
// http://www.onvif.org/ver20/media/wsdl. Otherwise Media (ver10,
// http://www.onvif.org/ver10/media/wsdl) is used. Tokens stay on the
// service that issued them. The result records which service answered.
// A hard fault stops the ladder. ActionNotSupported falls through.
type Media struct{}
