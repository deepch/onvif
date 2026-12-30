module github.com/deepch/onvif/tools/mqtt

go 1.26.0

replace github.com/deepch/onvif => ../..

require (
	github.com/deepch/onvif v0.0.0
	github.com/eclipse/paho.mqtt.golang v1.5.2
)

require (
	github.com/gorilla/websocket v1.5.3 // indirect
	golang.org/x/net v0.55.0 // indirect
	golang.org/x/sync v0.19.0 // indirect
)
