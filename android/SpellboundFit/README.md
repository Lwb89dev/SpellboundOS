# SpellboundFit per Android

Companion di SpellboundOS con interfaccia Material, temi chiaro e scuro e
icona adattiva squircle. Gestisce ricerca BLE, associazione, stato del watch,
richieste per i sensori e GPS e sincronizzazione dell'ora. Il bridge Android
per le notifiche e le svolte Roadstr usa la stessa connessione autenticata.

## Build e avvio

Esegui dal root del repo. L'APK debug si costruisce offline con JDK 17+,
Android SDK 35 e i build tools. Il binario ARM64 è destinato allo userspace
Linux del watch.

```sh
make android-apk
make pixel-watch3-companion
```

Gli output sono `build/android/SpellboundFit-debug.apk` e
`build/pixel-watch3/spellbound-arm64`.

Per avviare il servizio lato watch servono un adattatore BLE funzionante,
D-Bus di sistema e `bluetoothd`. Su una console del watch, con un volume
persistente disponibile, genera e sblocca l'archivio.

```sh
./spellbound-arm64 companion provision /var/lib/spellboundfit/pairing.bin
./spellbound-arm64 companion serve /var/lib/spellboundfit/pairing.bin
```

Il primo comando genera una chiave condivisa casuale da 32 byte. Trasferisci
il valore mostrato direttamente nel campo mascherato della companion.
Seleziona il watch trovato via BLE, salva l'associazione e premi
**Connetti**. Il servizio pubblica `SB Watch` con l'UUID del progetto.
Per una prova locale su Linux x86_64 usa il binario di `make
pixel-watch3-host` con gli stessi argomenti e un archivio di prova.

Il backend iniziale legge batteria e uptime da Linux e riporta quali
comandi può eseguire. La UI abilita battito, passi e GPS in base ai flag
annunciati e aggiorna gli interruttori dopo la risposta del watch.
L'attivazione effettiva di questi tre controlli attende i driver del Pixel
Watch. Per consentire la sincronizzazione dell'orologio di sistema
avvia il servizio sul watch con `--allow-clock-set` e il permesso Linux
per impostare l'ora. Il bridge di notifiche e Roadstr ha già il percorso
Android. La visualizzazione di questi eventi nella UI Linux è ancora da
collegare. Bluetooth e driver dei sensori del Pixel Watch 3 vanno verificati
sul dispositivo.

## Protezione della coppia

- **Android** cifra la chiave condivisa con AES-256-GCM. La chiave AES è
  non esportabile e gestita da Android Keystore. Il record associa la chiave
  cifrata all'indirizzo BLE. Una chiave personalizzata di una vecchia
  installazione viene trasferita nel formato cifrato, mentre il valore
  predefinito da demo viene rimosso. **Rimuovi associazione** elimina il
  record e la sua chiave Keystore. [Android Keystore](https://developer.android.com/privacy-and-security/keystore)
- **Linux** salva la chiave in un archivio AES-256-GCM con salt e nonce casuali.
  La chiave di cifratura dell'archivio deriva dalla passphrase con scrypt
  (`N=131072, r=8, p=1`). La passphrase si inserisce sulla console senza
  eco. L'archivio è privato al suo proprietario e la procedura di provisioning
  preserva un archivio già presente.
- **BLE** mantiene il formato SpellboundFit v1. HKDF-SHA-256 deriva chiavi
  ChaCha20-Poly1305 distinte per direzione da una chiave condivisa e nonce
  freschi. La prova HMAC autentica il watch e il primo scambio cifrato
  ping/pong conferma che il telefono possiede la chiave. I comandi applicativi
  partono dopo questa conferma. I contatori respingono i replay. L'associazione
  v1 si basa sulla chiave condivisa e non introduce forward secrecy.

Il nuovo servizio GATT usa l'UUID `8d53a401-52c0-4b71-9e2f-aee7cfde4800`.
Il prefisso di lunghezza a 16 bit little-endian appartiene al trasporto BLE
e permette di ricomporre i record anche con frammenti da 20 byte. Il percorso
manuale conserva la compatibilità con il vecchio servizio UART. I frame
`0x60` (lettura stato), `0x61` (impostazione) e `0x62` (stato)
aggiungono al protocollo i bit per battito, passi e GPS. I valori sconosciuti
nella telemetria usano tutti i bit a uno. [GATT BlueZ](https://github.com/bluez/bluez/blob/master/doc/org.bluez.GattManager.rst)

## Verifica

```sh
python3 -m unittest tests.test_android_companion -v
make pixel-watch3-test
```

La suite Android compila l'app, verifica firma APK e interoperabilità con il
peer C preesistente. La suite Linux prova l'autenticazione e i comandi
Java ↔ Go, il rifiuto del replay, l'archivio cifrato e registrazione e
frammentazione GATT su un D-Bus di prova.

## Notifiche Nostr ed effetti

La companion riconosce like, commenti e zap di Mialuna e Outkast (frasi
localizzate di Mialuna, "liked / replied to / zapped your note" di Outkast) e
li invia al watch con categoria e importo, così parte l'animazione giusta.
Messaggi privati, nuovi follower e altre app restano notifiche normali.

La scheda **Effetti** mostra in anteprima il fulmine dello zap e il cuore del
like, con i colori dei due client, e può inviare la stessa notifica
all'orologio. L'anteprima gira in una WebView locale, senza rete, con gli
script condivisi di `fx/` copiati nell'APK in fase di build.
