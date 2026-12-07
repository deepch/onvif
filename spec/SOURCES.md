# ONVIF 26.06 specification snapshot

Self-contained copy of the service WSDLs and every schema they import, including nested imports. Fetched on 2026-12-07. `schemaLocation` and `location` values on `import`, `include`, and `redefine` point at files in this tree, so a reader does not fetch them again.

Service WSDLs requested: 25. Documents committed: 42.

`wsdl:operation` elements: 1254.
Of those, 627 are inside `wsdl:portType` and 627 are inside `wsdl:binding`.
A binding operation repeats a portType operation for SOAP. It is not an extra operation. No operations were added or removed.

The 25 ONVIF service WSDLs contain 614 portType operations. The imported WS-Notification file `bw-2.wsdl` contains 13 more, which is why the portType total is 627 rather than 623. `event.wsdl` declares 10 portType operations and binds those plus the 13 notification operations, so its binding count is 23.

No fetched document imported the deprecated remote-discovery proxy, the analytics-device WSDL, or a YAML file. Those documents are not in this snapshot.

## Files

| File | URL fetched | Date | HTTP status |
| --- | --- | --- | --- |
| `spec/wsdl/docs.oasis-open.org/wsn/bw-2.wsdl` | http://docs.oasis-open.org/wsn/bw-2.wsdl (response URL https://docs.oasis-open.org/wsn/bw-2.wsdl) | 2026-12-07 | 200 |
| `spec/wsdl/docs.oasis-open.org/wsrf/rw-2.wsdl` | http://docs.oasis-open.org/wsrf/rw-2.wsdl (response URL https://docs.oasis-open.org/wsrf/rw-2.wsdl) | 2026-12-07 | 200 |
| `spec/wsdl/ver10/accessrules/wsdl/accessrules.wsdl` | https://www.onvif.org/ver10/accessrules/wsdl/accessrules.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/actionengine.wsdl` | https://www.onvif.org/ver10/actionengine.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/advancedsecurity/wsdl/advancedsecurity.wsdl` | https://www.onvif.org/ver10/advancedsecurity/wsdl/advancedsecurity.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/appmgmt/wsdl/appmgmt.wsdl` | https://www.onvif.org/ver10/appmgmt/wsdl/appmgmt.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/authenticationbehavior/wsdl/authenticationbehavior.wsdl` | https://www.onvif.org/ver10/authenticationbehavior/wsdl/authenticationbehavior.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/credential/wsdl/credential.wsdl` | https://www.onvif.org/ver10/credential/wsdl/credential.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/device/wsdl/devicemgmt.wsdl` | https://www.onvif.org/ver10/device/wsdl/devicemgmt.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/deviceio.wsdl` | https://www.onvif.org/ver10/deviceio.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/display.wsdl` | https://www.onvif.org/ver10/display.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/events/wsdl/event.wsdl` | https://www.onvif.org/ver10/events/wsdl/event.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/media/wsdl/media.wsdl` | https://www.onvif.org/ver10/media/wsdl/media.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/pacs/accesscontrol.wsdl` | https://www.onvif.org/ver10/pacs/accesscontrol.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/pacs/doorcontrol.wsdl` | https://www.onvif.org/ver10/pacs/doorcontrol.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/provisioning/wsdl/provisioning.wsdl` | https://www.onvif.org/ver10/provisioning/wsdl/provisioning.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/receiver.wsdl` | https://www.onvif.org/ver10/receiver.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/recording.wsdl` | https://www.onvif.org/ver10/recording.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/replay.wsdl` | https://www.onvif.org/ver10/replay.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/schedule/wsdl/schedule.wsdl` | https://www.onvif.org/ver10/schedule/wsdl/schedule.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/search.wsdl` | https://www.onvif.org/ver10/search.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/thermal/wsdl/thermal.wsdl` | https://www.onvif.org/ver10/thermal/wsdl/thermal.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver10/uplink/wsdl/uplink.wsdl` | https://www.onvif.org/ver10/uplink/wsdl/uplink.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver20/analytics/wsdl/analytics.wsdl` | https://www.onvif.org/ver20/analytics/wsdl/analytics.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver20/imaging/wsdl/imaging.wsdl` | https://www.onvif.org/ver20/imaging/wsdl/imaging.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver20/media/wsdl/media.wsdl` | https://www.onvif.org/ver20/media/wsdl/media.wsdl | 2026-12-07 | 200 |
| `spec/wsdl/ver20/ptz/wsdl/ptz.wsdl` | https://www.onvif.org/ver20/ptz/wsdl/ptz.wsdl | 2026-12-07 | 200 |
| `spec/xsd/docs.oasis-open.org/wsn/b-2.xsd` | http://docs.oasis-open.org/wsn/b-2.xsd (response URL https://docs.oasis-open.org/wsn/b-2.xsd) | 2026-12-07 | 200 |
| `spec/xsd/docs.oasis-open.org/wsn/t-1.xsd` | http://docs.oasis-open.org/wsn/t-1.xsd (response URL https://docs.oasis-open.org/wsn/t-1.xsd) | 2026-12-07 | 200 |
| `spec/xsd/docs.oasis-open.org/wsrf/bf-2.xsd` | http://docs.oasis-open.org/wsrf/bf-2.xsd (response URL https://docs.oasis-open.org/wsrf/bf-2.xsd) | 2026-12-07 | 200 |
| `spec/xsd/docs.oasis-open.org/wsrf/r-2.xsd` | http://docs.oasis-open.org/wsrf/r-2.xsd (response URL https://docs.oasis-open.org/wsrf/r-2.xsd) | 2026-12-07 | 200 |
| `spec/xsd/onvif/ver10/pacs/types.xsd` | https://www.onvif.org/ver10/pacs/types.xsd | 2026-12-07 | 200 |
| `spec/xsd/onvif/ver10/schema/common.xsd` | https://www.onvif.org/ver10/schema/common.xsd | 2026-12-07 | 200 |
| `spec/xsd/onvif/ver10/schema/metadatastream.xsd` | https://www.onvif.org/ver10/schema/metadatastream.xsd | 2026-12-07 | 200 |
| `spec/xsd/onvif/ver10/schema/onvif.xsd` | https://www.onvif.org/ver10/schema/onvif.xsd | 2026-12-07 | 200 |
| `spec/xsd/onvif/ver20/analytics/humanbody.xsd` | https://www.onvif.org/ver20/analytics/humanbody.xsd | 2026-12-07 | 200 |
| `spec/xsd/onvif/ver20/analytics/humanface.xsd` | https://www.onvif.org/ver20/analytics/humanface.xsd | 2026-12-07 | 200 |
| `spec/xsd/www.w3.org/2001/xml.xsd` | https://www.w3.org/2001/xml.xsd | 2026-12-07 | 200 |
| `spec/xsd/www.w3.org/2003/05/soap-envelope.xsd` | https://www.w3.org/2003/05/soap-envelope | 2026-12-07 | 200 |
| `spec/xsd/www.w3.org/2004/08/xop/include.xsd` | https://www.w3.org/2004/08/xop/include | 2026-12-07 | 200 |
| `spec/xsd/www.w3.org/2005/05/xmlmime.xsd` | https://www.w3.org/2005/05/xmlmime | 2026-12-07 | 200 |
| `spec/xsd/www.w3.org/2005/08/addressing/ws-addr.xsd` | https://www.w3.org/2005/08/addressing/ws-addr.xsd | 2026-12-07 | 200 |

## Operations by WSDL

| WSDL | portType | binding |
| --- | --- | --- |
| `spec/wsdl/docs.oasis-open.org/wsn/bw-2.wsdl` | 13 | 0 |
| `spec/wsdl/docs.oasis-open.org/wsrf/rw-2.wsdl` | 0 | 0 |
| `spec/wsdl/ver10/accessrules/wsdl/accessrules.wsdl` | 9 | 9 |
| `spec/wsdl/ver10/actionengine.wsdl` | 10 | 10 |
| `spec/wsdl/ver10/advancedsecurity/wsdl/advancedsecurity.wsdl` | 62 | 62 |
| `spec/wsdl/ver10/appmgmt/wsdl/appmgmt.wsdl` | 8 | 8 |
| `spec/wsdl/ver10/authenticationbehavior/wsdl/authenticationbehavior.wsdl` | 17 | 17 |
| `spec/wsdl/ver10/credential/wsdl/credential.wsdl` | 28 | 28 |
| `spec/wsdl/ver10/device/wsdl/devicemgmt.wsdl` | 103 | 103 |
| `spec/wsdl/ver10/deviceio.wsdl` | 29 | 29 |
| `spec/wsdl/ver10/display.wsdl` | 10 | 10 |
| `spec/wsdl/ver10/events/wsdl/event.wsdl` | 10 | 23 |
| `spec/wsdl/ver10/media/wsdl/media.wsdl` | 79 | 79 |
| `spec/wsdl/ver10/pacs/accesscontrol.wsdl` | 24 | 24 |
| `spec/wsdl/ver10/pacs/doorcontrol.wsdl` | 19 | 19 |
| `spec/wsdl/ver10/provisioning/wsdl/provisioning.wsdl` | 8 | 8 |
| `spec/wsdl/ver10/receiver.wsdl` | 8 | 8 |
| `spec/wsdl/ver10/recording.wsdl` | 25 | 25 |
| `spec/wsdl/ver10/replay.wsdl` | 4 | 4 |
| `spec/wsdl/ver10/schedule/wsdl/schedule.wsdl` | 18 | 18 |
| `spec/wsdl/ver10/search.wsdl` | 18 | 18 |
| `spec/wsdl/ver10/thermal/wsdl/thermal.wsdl` | 8 | 8 |
| `spec/wsdl/ver10/uplink/wsdl/uplink.wsdl` | 4 | 4 |
| `spec/wsdl/ver20/analytics/wsdl/analytics.wsdl` | 14 | 14 |
| `spec/wsdl/ver20/imaging/wsdl/imaging.wsdl` | 11 | 11 |
| `spec/wsdl/ver20/media/wsdl/media.wsdl` | 59 | 59 |
| `spec/wsdl/ver20/ptz/wsdl/ptz.wsdl` | 29 | 29 |
| Total | 627 | 627 |
