# SpellboundFit per Android

La companion Android di SpellboundOS usa la palette di OUTKAST in
modalità chiara e scura. **Orologio** raccoglie associazione, stato e sensori.
**Studio** contiene l’editor dei quadranti e le anteprime SpellboundFx.
**Store** cerca e installa le app per il watch. **Impostazioni** contiene
associazione, notifiche, identità Nostr, relay e dati.
[Palette OUTKAST](https://github.com/Lwb89dev/outkast/blob/a71385232bc6b21d301de1c3720507cab7c8ea44/app/src/main/kotlin/net/primal/android/theme/colors/Outkast.kt)

## Build e avvio

Esegui dal root del repo con JDK 17+, Android SDK 35, Build Tools 36.0.0,
Android NDK 28 e Go 1.25+. La build offline richiede che le dipendenze Go
siano già presenti nella cache. Usa `GO` o `ANDROID_NDK_HOME` per selezionare
l’eseguibile Go o l’NDK.

La dettatura usa Parakeet (NVIDIA) tramite whisper.cpp 1.9.6, compilato con CMake 3.22+ solo per ARM64
(`speech/`). `build_apk.py` scarica il sorgente la prima volta in
`build/android/whisper`, a commit e SHA-256 fissati; poi non serve più la rete.
Il modello (Parakeet TDT 0.6B v3, CC BY 4.0, 416 MB) non è nell’APK: si scarica una volta da
**Impostazioni**, con verifica SHA-256. L’audio non lascia il telefono.

Il modello leggero (TinyASR, Apache 2.0, 34–41 MB per gruppo di lingue) usa tinyasr, una libreria in
Rust: serve Rust 1.100.0 (`rustup toolchain install 1.100.0 --profile minimal`, oppure `RUSTC`).
Sorgente e libreria standard per Android finiscono in `build/android/tinyasr`, a commit e SHA-256 fissati.
`speech/tiny_try.cpp` prova il riconoscitore sul computer: compila tinyasr con `rustc` per il PC, con le
stesse opzioni di `build_tinyasr`, poi collega `tiny.cpp`, `tiny_try.cpp` e la libreria.

```sh
make android-apk
make pixel-watch3-companion
```

Gli output sono `build/android/SpellboundFit-debug.apk` e
`build/pixel-watch3/spellbound-arm64`. L’APK usa il package e la firma debug
esistenti. La build Gradle `assembleDebug` usa le stesse sorgenti Go, gli
stessi asset e la configurazione di firma Gradle. Le librerie Nostr sono
incluse per ARM64, ARMv7, x86_64 e x86.

### APK di release

```sh
make android-release
```

Crea `build/android/SpellboundFit-<versione>.apk`, firmato con la chiave di
release. La chiave sta fuori dal repo: per default in
`../keystores/spellboundfit/spellboundfit-release.jks`, o dove indica
`SPELLBOUNDFIT_KEYSTORE`. La password viene chiesta nel terminale, oppure letta
da `SPELLBOUNDFIT_KEYSTORE_PASSWORD`; non va scritta in nessun file del repo.
La build si ferma se il certificato non è quello di release, se l’APK è
debuggable o se contiene il percorso della home di chi compila. Anche Gradle
(`assembleRelease`) firma con quella chiave quando la variabile con la password
è impostata. La versione si cambia solo in `app/build.gradle`.

Debug e release hanno firme diverse: per passare dall’una all’altra l’app va
disinstallata, perdendo dati, accesso Nostr e associazione con il watch.

## Primo avvio

La prima volta l'app apre una guida di tre pagine (`Onboarding.java`): che cos'è, l'accesso con
Nostr (servirà a SBStore, si può rimandare) e i permessi con il loro motivo. Chiede Bluetooth
(posizione fino ad Android 11), notifica di stato, contatti e accesso alle notifiche. Il microfono
si chiede solo dove il modello vocale locale non può girare. Un permesso negato non blocca l'app.
Chi aggiorna vede la guida una volta.

## Identità Nostr

- **Amber** richiede la chiave pubblica tramite NIP-55. Il controllo di firma
  apre Amber e verifica sul telefono che la risposta firmi esattamente la
  prova.
- **Bunker** collega l’account via NIP-46 e NIP-44 attraverso i relay WSS
  indicati dal firmatario. Le richieste partono quando l’utente conferma
  l’accesso o usa **Verifica firma**. Se serve un’approvazione sul web, la
  companion chiede prima di aprire il browser. La sessione conserva la
  chiave client, la chiave del firmatario e i relay. Il token iniziale
  viene usato durante la procedura di accesso.
- **Sola lettura** accetta una `npub` o la corrispondente chiave pubblica
  esadecimale.
- L'app non chiede mai una chiave privata (`nsec`): sta nel firmatario. Chi
  era entrato con una nsec in una versione precedente resta collegato finché
  non esce, perché quella potrebbe essere la sua unica copia.
- La sessione bunker (e un'eventuale vecchia nsec) è cifrata con Android Keystore. **Esci** rimuove l’identità e la chiave locale
  dall’app. La prova di firma non pubblica l’evento e le credenziali
  Nostr restano sul telefono.
- La scheda mostra il **nome** scelto nel profilo Nostr (kind 0), non la
  `npub`, che si può sempre copiare. Quando la scheda è aperta, al massimo una
  volta al giorno, l’app lo chiede ai relay dell’elenco (al massimo i
  primi cinque), che vedono quindi la chiave pubblica e
  l’indirizzo IP. La firma del profilo viene controllata e il nome resta sul
  telefono.

## Studio

Scegli un modello, aggiungi widget o forme, quindi trascina gli elementi
sulla tela o usa i controlli di posizione. Ruota, ridimensiona, riordina
o duplica i livelli. **Tela** controlla sfondo, accento, effetti, aggancio
alla griglia e anteprima da 41 o 45 mm. **File** salva copie nella libreria
locale o trasferisce file `.spellface` tramite il selettore Android.

**Attiva sul watch** richiede un collegamento BLE v2 autenticato e la
capacità di installazione annunciata da SpellboundOS. Il watch conferma
solo dopo aver validato e scritto il file nello spazio di stato. Nelle
impostazioni del watch, **TAP HERE: RESET FACE** ripristina il quadrante
integrato. I valori mostrati nell’editor sono dimostrativi.
[Formato .spellface](../../docs/SPELLFACE.md)

## Associazione BLE

Il modo normale non richiede di copiare nulla: sul watch *Impostazioni → Associa telefono → Avvia associazione* (finestra di 2 minuti), nell'app *Associa orologio* e tocca il tuo watch nell'elenco. Su entrambi compare lo stesso numero di sei cifre: se coincide tocca *Corrisponde* sul telefono e *Uguale* sul watch, se no *Diverso*. La chiave da 32 byte si crea insieme (ECDH P-256 con commit-and-reveal) e il watch la salva solo dopo il tuo tocco; una chiave precedente smette di valere. Protocollo e minacce: [PAIRING.md](../../docs/PAIRING.md).

Il modo manuale resta per un watch associato da console: *Associa orologio → Chiave manuale* chiede l'indirizzo e la chiave esadecimale di 64 caratteri (`companion pairing-key`).

L'indirizzo Bluetooth del watch è casuale, diverso per ogni watch e fisso una volta scelto; l'app non lo dà per scontato e cerca il watch per UUID di servizio (`WatchLocator`), aggiornando l'indirizzo salvato se serve. Se non lo trova, il watch dev'essere acceso, con Bluetooth attivo e a portata.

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
- **BLE** usa v2 con X25519 effimero e autenticazione tramite la chiave
  condivisa. HKDF-SHA-256 deriva chiavi ChaCha20-Poly1305 distinte per direzione.
  I contatori respingono i replay e i comandi partono dopo la conferma cifrata
  ping/pong. Il protocollo v1 resta compatibile con il percorso UART legacy.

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

## Permessi

- **Accesso alle notifiche** (`WatchNotificationListener`): senza, il telefono può essere collegato al watch ma nessuna notifica arriva. L'app lo segnala con una scheda d'avviso in cima e apre la schermata di sistema. Non va revocato dalle impostazioni di sistema mentre il servizio gira.
- **Notifiche dell'app** (Android 13+): l'app chiede `POST_NOTIFICATIONS` per la notifica fissa del servizio in primo piano che tiene vivo il collegamento.
- **Bluetooth** (vicino): per cercare il watch e collegarsi.

Il servizio in primo piano riprova il collegamento ogni 15 s mentre l'app è in background.

## Quali notifiche arrivano al watch

- **Scegli le app**: dalla schermata principale si decide, app per app, chi può mandare notifiche al watch.
- **Chiamate**: quando si risponde o si chiude dal telefono, il watch smette di squillare.
- **Kratos** (`dev.spellboundfit.kratos`): le schede dell'allenamento arrivano con i loro pulsanti; gli aggiornamenti della stessa scheda sono silenziosi.
- **Roadstr**: vibra solo una nuova istruzione; la distanza si aggiorna in silenzio.

## App per l'orologio

**Store**, nella barra in basso, cerca le app pubblicate su Nostr (NIP-82, come
Zapstore), le installa, le aggiorna e le rimuove. Impostazioni → **Relay Nostr**
mostra i relay e i cataloghi, dice quali rispondono e permette di aggiungerli e
toglierli (al massimo dieci); vengono contattati solo quando è aperta una pagina
che li usa. Firme e file sono controllati
due volte, sul telefono e sull'orologio. Dettagli: `docs/WATCH_APPS.md`.

Quando si apre, l'app si ricollega da sola al watch, a meno che non sia stato scollegato con **Disconnetti**.

## Notifiche Nostr ed effetti

La companion riconosce like, commenti e zap di Mialuna e Outkast (frasi
localizzate di Mialuna, "liked / replied to / zapped your note" di Outkast) e
li invia al watch con categoria e importo, così parte l'animazione giusta.
Messaggi privati, nuovi follower e altre app restano notifiche normali.

La voce **SpellboundFx** nello Studio mostra in anteprima il fulmine dello zap e il cuore del
like, con i colori dei due client, e può inviare la stessa notifica
all'orologio. L'anteprima gira in una WebView locale, senza rete, con gli
script condivisi di `fx/` copiati nell'APK in fase di build.
