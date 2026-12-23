# onvif

[English](../../README.md) | [简体中文](../zh/README.md) | [हिन्दी](../hi/README.md) | [Español](../es/README.md) | **Français** | [العربية](../ar/README.md) | [বাংলা](../bn/README.md) | [Português (Brasil)](../pt/README.md) | [Русский](../ru/README.md) | [اردو](../ur/README.md)

Un client ONVIF pour Go, avec un petit programme local qui trouve les caméras, lit l'image en direct dans le navigateur, pilote le PTZ et ouvre chaque service que la caméra annonce.

<p align="center">
  <img src="../../doc/img/devices.png" alt="onvif-ui avec la caméra Lobby trouvée à 10.0.0.20, son image fixe dans la liste des appareils et l'image en direct en lecture" width="96%">
</p>
<p align="center">
  <img src="../../doc/img/live.png" alt="Image en direct avec le pavé PTZ à boutons carrés, les boutons de zoom et les préréglages Door et Gate" width="48%">
  &nbsp;
  <img src="../../doc/img/section.png" alt="La section Media2 ouverte, avec l'encodeur vidéo et les données GetProfiles du profil Main" width="48%">
</p>

Les captures montrent une fausse caméra, Lobby à 10.0.0.20, ouverte par l'utilisateur operator. L'image est une mire de test générée.

`github.com/deepch/onvif` est un client ONVIF pour Go. Il nécessite Go 1.26.0. La licence est MIT.

Les liaisons générées couvrent le jeu WSDL ONVIF 26.06 : 614 opérations de service plus 13 opérations de notification, et s'accompagnent d'un moteur d'exécution écrit à la main. La conformité de profil est une tranche de cette surface.

## v0.5.0

Diagnostics compare les fonctions des caméras, exporte uniquement les indicateurs et les compteurs, affiche les enregistrements et permet de modifier les réglages de plusieurs profils après confirmation. Le son AAC-LC est facultatif. Utilisez `-saved ""` pour désactiver la mémorisation du mot de passe.

Si GetProfiles de Media2 renvoie ErrActionNotSupported, le client essaie Media. Une connexion réussie vide le cache.

[Exemples du SDK et couverture T/G/M](../coverage.md) · `Information` · `SnapshotForProfile` · `Move` · `Stop` · `WatchEvents` · `Recordings` · `ReplayURI` · `ParseMetadata`

## Démarrage rapide

### Lancer le programme

Téléchargez l'archive de votre système depuis [Releases](https://github.com/deepch/onvif/releases), décompressez-la et lancez-la.

```
./onvif-ui
http://127.0.0.1:8787
```

Ouvrez l'adresse affichée. Saisissez l'identifiant de la caméra, appuyez sur **Search** et choisissez une caméra. Pour ouvrir une caméra par son adresse, saisissez-la, par exemple `10.0.0.20`, puis appuyez sur **Open**. Le programme n'écoute que sur loopback. `-addr` choisit un autre port loopback. Ctrl+C l'arrête.

Sur macOS, un binaire téléchargé peut être mis en quarantaine. `xattr -d com.apple.quarantine onvif-ui` la retire.

### Lancer depuis les sources

Go 1.26.0 ou plus récent.

```
git clone https://github.com/deepch/onvif
cd onvif/tools/ui
go run .
```

Un binaire statique :

```
cd tools/ui
CGO_ENABLED=0 go build -o onvif-ui .
```

## Installation

```
go get github.com/deepch/onvif@v0.5.0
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
defer session.Close()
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
