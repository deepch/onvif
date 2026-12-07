# onvif

`github.com/deepch/onvif` est un client ONVIF pour Go. Il nécessite Go 1.26.0. La licence est MIT.

Les liaisons générées couvrent le jeu WSDL ONVIF 26.06 : 614 opérations de service plus 13 opérations de notification, et s'accompagnent d'un moteur d'exécution écrit à la main. La conformité de profil est une tranche de cette surface. La conception est dans [ARCHITECTURE.md](../../ARCHITECTURE.md).

## Installation

```
go get github.com/deepch/onvif
```

## Session

`Open` enregistre le point de terminaison de l'appareil et n'établit pas de connexion. `Connect` s'authentifie lorsque l'appareil le demande, puis lie les adresses de service issues de `GetServices`. Des identifiants vides restent anonymes.

```go
session, err := onvif.Open(onvif.Config{
    Endpoint: endpoint,
    Username: username,
    Password: password,
})
if err != nil {
    return err
}
if err := session.Connect(ctx); err != nil {
    return err
}
```

`examples/connect` lit `-addr`, `-username` et `-password`, appelle `Open` et `Connect`, puis affiche les services liés, les profils mis en cache et un URI de flux.

## Profils

`Profiles` récupère la liste des médias une fois et la met en cache. Un appel ultérieur à `Profiles` n'envoie pas `GetProfiles`. `RefreshProfiles` récupère de nouveau. `Stream` demande `GetStreamUri` pour un profil que l'appelant possède déjà.

Media2 (`http://www.onvif.org/ver20/media/wsdl`) est utilisé lorsque cet espace de noms est lié. Sinon, la façade utilise Media (`http://www.onvif.org/ver10/media/wsdl`). Un jeton reste sur le service qui l'a émis.

## Découverte

`Discover.Probe` est l'appel public de découverte. Il utilise une connexion de paquets fournie par l'appelant. Le balayage de sous-réseau reste désactivé, sauf si l'appelant l'active.

```go
conn, err := net.ListenPacket("udp4", ":0")
if err != nil {
    return err
}
defer conn.Close()

devices, err := onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{})
```

`examples/discover` est cet appel. Il ne lie pas UDP 3702.

## Événements

Les événements sont un pull-point explicite : créer, tirer, renouveler, se désabonner. `Connect` ne s'abonne pas.

```go
sub, err := onvif.NewSubscription(session, onvif.SubscriptionConfig{
    Endpoint: eventXAddr,
})
if err != nil {
    return err
}
if _, err := sub.Create(ctx); err != nil {
    return err
}
if _, err := sub.Pull(ctx); err != nil {
    return err
}
if err := sub.Renew(ctx); err != nil {
    return err
}
if err := sub.Unsubscribe(ctx); err != nil {
    return err
}
```

`examples/events` exécute cette séquence sur une session connectée.

## tools/ui

[`tools/ui`](../../tools/ui) est un programme local pour Windows et Mac. C'est un module distinct. Ce n'est pas un exemple.
