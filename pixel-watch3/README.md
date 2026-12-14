# SpellboundOS su Pixel Watch 3

SpellboundOS parte da flash sul Pixel Watch 3 (`boot_b` e `userdata`; Wear OS si
può ripristinare, vedi il [manifest di installazione](../docs/PERSISTENT_INSTALL_MANIFEST.md))
con un userspace Go che gira come PID 1 su un kernel Linux 6.6 e i moduli vendor
Qualcomm. Questa pagina raccoglie la prima prova sul watch, la costruzione delle
immagini e i comandi del sistema; stato e lavoro aperto stanno nella
[roadmap](../docs/IMPLEMENTATION_ROADMAP.md) e nel [registro di lavoro](../PROGRESS.md).

## Prima prova sul watch

1. Leggi il codice modello dall'etichetta della scatola o dalle informazioni
   normative del watch. La foto del frontale e il cinturino nero lasciano
   aperte tutte e quattro le varianti. Collega al computer la base USB
   originale, abilita ADB via USB e acquisisci il report con `probe.py adb`.
2. Entra in Fastboot e acquisisci il report con `probe.py fastboot`. Verifica
   che corrisponda al modello. Prova il ritorno da recovery a Wear OS e
   identifica il pacchetto di ripristino compatibile prima di eseguire lo
   sblocco OEM, che comporta un wipe. I file stock di riferimento sono
   catalogati sotto [Wipe, prova in RAM e flash](#wipe-prova-in-ram-e-flash).
3. Sul watch identificato e sbloccato, apri un terminale di monitoraggio
   USB e usa `fastboot boot` dal secondo. Sostituisci `SERIAL` con il numero
   mostrato da `fastboot devices -l`. L'esempio usa il candidato 6.12.
   Se il report ADB indica un kernel 5.15, prova `trial-boot-msm.img`.
   Il candidato in questa prova vive in RAM.

   ```sh
   udevadm monitor --kernel --subsystem-match=tty
   ```

   ```sh
   fastboot -s SERIAL boot build/pixel-watch3/trial-boot.img
   ```

4. Con il candidato MSM 5.15, se appare un dispositivo `ttyACM`, leggi
   quello appena enumerato. Il gadget seriale Linux usa `0525:a4a7`.
   Il messaggio `SPELLBOUND_PID1_READY` prova che è partito l'init di
   SpellboundOS. La build 6.12 esclude i moduli vendor del controller USB,
   quindi per quel candidato osserva il log del kernel se accessibile e
   il ritorno previsto dopo circa 45 secondi. Un `OKAY` in Fastboot indica
   che il comando è stato accettato. Il solo riavvio a tempo o la sola
   enumerazione USB restano indizi.

   ```sh
   lsusb -d 0525:a4a7
   timeout 50s cat /dev/ttyACM0
   ```

   `ttyACM0` è un esempio. Usa il nodo mostrato da `udevadm`.
   Se il terminale di lettura non ha accesso al nodo, usa una sessione
   locale con i permessi sulla porta. Se il candidato si ferma prima del
   segnale, controlla il messaggio Fastboot e lo stato USB e torna in
   Fastboot tramite il gesto sulla schermata con la G. Per `luna` è
   disponibile l'UEFI WOA come controllo separato del trasporto, con una
   build dedicata anche a `selene`.
   [Release WOA](https://github.com/WOA-Project/mu_seluna_platforms/releases/tag/v0) ·
   [Recovery Google](https://support.google.com/googlepixelwatch/answer/13579198)

## Companion Android

La companion e il servizio Linux sono documentati nella [guida SpellboundFit](../android/SpellboundFit/README.md). Il servizio richiede D-Bus, BlueZ e un adattatore Bluetooth operativo. Le immagini del primo avvio conservano il profilo diagnostico.

## Associazione del telefono

Niente chiave da copiare: sul watch *Impostazioni → Associa telefono*, nell'app *Associa orologio*, poi si confronta il numero di sei cifre che compare su entrambi e si conferma su entrambi. La chiave si crea insieme (ECDH P-256 con commit-and-reveal) e il watch la salva solo dopo il tuo tocco. Dettagli e protocollo in [`docs/PAIRING.md`](../docs/PAIRING.md). La chiave esadecimale da 64 caratteri resta solo come via manuale (*Chiave manuale* nell'app, `companion pairing-key` da console).

## Indirizzo Bluetooth

Ogni watch sceglie a caso il proprio indirizzo la prima volta (casuale, unicast, con il bit «localmente amministrato») e lo conserva in `ble/addr` su userdata, accanto alla chiave di pairing: due watch SpellboundOS non condividono più l'indirizzo e nessuno lo riconosce da un valore fisso (`companion ble-address` lo mostra, `--rotate` ne sceglie un altro). **Non cambia da solo nel tempo**: resta lo stesso finché non lo ruoti o non cancelli userdata, quindi un osservatore vicino può ancora seguire *quel* watch; la rotazione periodica non c'è. Poiché il valore non è prevedibile, la companion non lo dà per scontato: cerca il watch per UUID di servizio e aggiorna l'indirizzo salvato (`WatchLocator`). Vedi la [classe 23 del modello di minaccia](../docs/THREAT_MODEL.md).

## Credenziali e dati sul watch

- **Wi-Fi e signer NIP-46.** Le password Wi-Fi (`wifi.json`) e la chiave client NIP-46 (`nip46.json`) sono cifrate su disco con AES-256-GCM (`secret_store.go`). La chiave deriva con Argon2id dagli identificatori del watch (seriale del SoC e CID dell'eMMC, che non stanno su userdata) e da un salt casuale in `secrets/salt`. Una copia di userdata, un backup o un `diag save` non si apre su un'altra macchina. **Limite**: chi ha il watch in mano può avviare un'immagine propria con il bootloader sbloccato e ricavare la stessa chiave. I file in chiaro delle versioni precedenti si convertono da soli al primo avvio.
- **Chiave di pairing** (`ble/psk`): per ora un file `0600` non cifrato (vedi il [debito tecnico](../docs/TECHNICAL_DEBT.md)).
- **`nsec`**: non arriva mai sul watch, la firma resta sul telefono (NIP-46 o NIP-55).
- **Console USB.** La console sulla porta USB è una shell root. Al primo avvio di un'immagine con userdata montato il watch chiede sullo schermo se proteggerla: **PROTECT** crea una passphrase casuale di 12 caratteri (per esempio `K7QH-3MXD-W9PA`), la mostra una sola volta e ne salva solo l'hash Argon2id dopo due tocchi su *I WROTE IT DOWN*; **SKIP** lascia la console aperta; il tasto laterale rimanda la scelta. Con la passphrase impostata, ogni connessione parte bloccata: `unlock <passphrase>`; si blocca di nuovo dopo 10 minuti di inattività. `console status`, `console setup` (richiede di nuovo la scelta), `console pin set <passphrase>` e `console pin clear` completano i comandi. Se la passphrase va persa si recupera montando userdata dall'host e cancellando `console/pin`.
- **Bootloader.** Resta sbloccato e **non va ribloccato** con SpellboundOS sopra: un bootloader bloccato rifiuta l'immagine non firmata da Google, cancella userdata e potrebbe non lasciarsi più sbloccare. Perché e cosa servirebbe: [`docs/BOOTLOADER_LOCK.md`](../docs/BOOTLOADER_LOCK.md).

## Batteria: la sospensione automatica

Una giornata con `auto_suspend` spento è costata circa metà batteria (2026-12-12), perciò è protetta in tre modi: spegnerla (dal riquadro *Sospensione auto* o da *Impostazioni*) chiede conferma, si riaccende da sola dopo un'ora (orologio monotono, che un'ora di rete non sposta) e un valore «spento» rimasto salvato non sopravvive al riavvio. Accenderla non chiede nulla. `config set auto_suspend false` da console resta possibile per le prove e segue le stesse regole.

## Eseguire il prototipo

Servono Go 1.25 o successivo e Python 3.8 o successivo. Per l'emulazione
servono anche QEMU di sistema e un kernel Linux ARM64 per la macchina `virt`
con console PL011 e supporto initramfs gzip integrati.

```sh
make pixel-watch3-test pixel-watch3-host pixel-watch3-initramfs
build/pixel-watch3/spellbound demo
make pixel-watch3-qemu QEMU_ARM64_KERNEL=/percorso/al/kernel/Image
```

In QEMU, al prompt `spellbound>`, usa `demo` e poi `poweroff`. Il processo
`/init` vive nell'initramfs insieme ai nodi console e alla gerarchia base
(`/dev`, `/dev/pts`, `/proc`, `/sys`, `/run`, `/tmp`, `/etc`,
`/var/lib/spellbound`), imposta l'hostname `spellbound`, attiva `lo`, raccoglie
gli zombie (`SIGCHLD`) e avvia i servizi supervisionati (`ipc-bus`,
`power-mgr`, `input-mgr`, `sys-health`). La demo usa tre eventi sintetici
firmati e un orologio fissato per riprodurre le scadenze. Il file generato
`build/pixel-watch3/initramfs.cpio.gz` è il solo userspace.

## Infrastruttura OS userspace

Oltre ai comandi Nostr e companion, `/init` espone i sottosistemi di base dello
smartwatch:

- **Sistema e supervisor** (`init_sys.go`, `supervisor.go`): `sys status`,
  `sys log [limit]`, `svc list | start|stop|restart <name>`, `reboot`,
  `poweroff`.
- **Power e suspend** (`power.go`): telemetria sysfs batteria/ricarica,
  backlight, wake-lock con TTL e macchina a stati `active → dim → screen-off →
  suspended` su `/sys/power/state`. All'avvio `power sync-state apply all`
  rilascia i clock lasciati accesi dal bootloader e `power deep-idle boot`
  imposta la sospensione `s2idle`, come Wear OS. Se l'orologio non si risveglia
  (o viene riavviato a forza mentre dorme), dal boot successivo il deep idle
  resta spento finché non si dà `power deep-idle on`. Comandi: `power status |
  wake | brightness <1-100> | suspend [--force] | suspend-test <s> |
  sleep-test <s> | log [all] | sync-state [list] | deep-idle [status|on|off] |
  wakelock ...`. Il battito automatico (finestra PPG da 45 s ogni 15 min, era 5) non
  tiene sveglio il SoC: l'hub accumula i campioni (slot 2 della richiesta USF
  `StartSampling`, latenza massima di report; la FIFO tiene 95 campioni, quindi
  una raffica ogni ~3,8 s) e sveglia l'orologio con `autobahn-irq`; la RTC lo
  sveglia a fine finestra (anche se la finestra è già scaduta ma ancora aperta,
  così non resta in sospeso). Lo `StopSampling` non riceve risposta dall'hub: si
  aspettano solo 150 ms per sensore. Misura su richiesta: `sensors hr-now` (come il pulsante «Misura ora»: ricerca del polso, poi 30 s). Banco per il consumo a riposo: `power bench start [minuti per variante] [cicli] | stop | status` spegne in memoria, a turno, i sensori dell'hub; le righe del log batteria portano `charge=` e `bench=`. Prove: `sensors hr-window [secondi [force]]` avvia una
  finestra anche sul cradle, `diag usf-batch <slot> <secondi> <durata>` mostra
  quando arrivano i frame. `power log` mostra il log batteria corrente (5 min per riga,
  più una riga per ogni risveglio con il tempo da sveglio); `log all` include
  anche la generazione precedente (`battery.log.1`, dopo i 64 KB).
  **Risveglio al sollevamento del polso** (`wrist_wake.go`): la sessione USF
  del servizio fitness si iscrive ai rilevatori `TiltToWake` e `GazeSensor`
  dello hub (girano nel Cortex-M33, come su Wear OS; il secondo è lo stadio
  con modello ML sul giroscopio). Lo schermo si accende quando il `GazeSensor`
  conferma; un'inclinazione da sola tiene sveglio il SoC 3 s in attesa della
  conferma, e senza sottoscrizione al gaze vale l'inclinazione. Gli eventi
  svegliano anche il SoC sospeso (`autobahn-irq`). Si disattiva col toggle
  `imu` (`sensors set imu off`). L'evento è un float: 1.0 al sollevamento, 0.0
  quando il polso torna giù. I primi 100 eventi di ogni sensore e avvio finiscono
  nel log batteria (`wrist tilt event:`, `wrist gaze event:`); un rilevatore che
  riporta più di 20 eventi in 10 s viene spento per 10 minuti. Stato e regola:
  `sensors wrist [policy gaze|tilt]`. Lo schermo si spegne 5 s dopo l'ultimo
  tocco o sollevamento (attenuato a 3 s) e il SoC si sospende dopo 20 s
  (`config set dim_sec|off_sec|suspend_sec`).
- **Input `evdev` e display circolare** (`input.go`, `display.go`): decodifica
  touch (tap/swipe), corona rotativa (anche `REL_WHEEL_HI_RES`) e tasti fisici
  collegati al wake del power manager (la rotazione della corona scorre le
  liste solo se la si attiva nelle impostazioni: di default è spenta perché
  troppo sensibile; la pressione della corona è `KEY_POWER` su `qpnp_pon`, il
  tasto laterale `KEY_VOLUMEDOWN`); framebuffer `/dev/fb0` (RGB565/XRGB8888)
  con fallback offscreen `408×408` e rendering della status card OLED. Comandi:
  `input devices | recent | inject ...`, `display info | blank on|off |
  test-card [ppm]`.
- **Configurazione, cache offline ed Event Bus IPC** (`storage.go`, `bus.go`):
  scrittura atomica su `/var/lib/spellbound` (con fallback su `/run/spellbound`),
  pub/sub interno e socket Unix `/run/spellbound/bus.sock` in NDJSON. Le
  notifiche pubblicate sul bus svegliano il display, vengono salvate nella
  cache offline e aggiornano la status card OLED. Comandi: `config show | set
  <k> <v> | reset`, `bus history [n] | alerts | publish <topic> <type> [k=v...]`.

- **Watch UI Shell OLED e Bridge Companion** (`ui_shell.go`, `watch_bridge.go`):
  compositor circolare nativo con pagine in anello (quadrante, notifiche,
  riquadri rapidi, impostazioni), overlay per zap/like/commenti/chiamate,
  navigazione a swipe e tasti (corona: Home, dal quadrante il launcher, tenuta
  premuta il menu degli esercizi; tasto laterale: indietro, tenuto premuto
  Home; mappa completa in [`docs/UI_NAVIGATION.md`](../docs/UI_NAVIGATION.md)) e bridge
  completo dei frame cifrati BLE (`PROTO_NOTIFY_POST` con trailer Nostr
  categoria+sat, `PROTO_NAV_UPDATE`/`CLEAR`, `PROTO_CALL_STATE`). Comandi: `ui
  status | screen <home|alerts|road|settings> | render <ppm>`.
- **Sync Nostr/Roadstr e Signer remoto NIP-46** (`nostr_sync.go`, `nip46.go`):
  demone `nostr-sync` con wake-lock e deduplica per notifiche Outkast/Mialuna e
  segnalazioni Roadstr; client NIP-46 su NIP-44 (`bunker://`) per firmare
  reazioni kind 7 e voti Roadstr kind 1316 senza mai salvare `nsec` sul watch.
  Comandi: `signer status | pair <bunker://...> | clear | connect | ping |
  pubkey`, `sync status | now`.
- **Diagnostica hardware e partizioni (sola lettura)** (`diag.go`): inventario
  del board (`helios`/`sol`/`selene`/`luna`), slot A/B, display, input, radio,
  UDC USB, `pstore` e partizioni Android in sola lettura per il primo avvio.
  Comandi: `diag hardware [--json] | diag partitions | diag save [path]`.
- **Feedback aptico e rete/Wi-Fi** (`haptics.go`, `net.go`): pattern tattili
  differenziati per zap (scalati sui sat), like, commenti, chiamate, svolte e
  corona (su `/sys/class/leds/vibrator` QTI, `evdev` `ff-memless` o backend
  software) con mute DND; monitor di connettività `net-mgr` e client nativo
  `wpa_supplicant` su socket Unix datagram con profili Wi-Fi cifrati su disco (vedi *Credenziali e dati sul watch*).
  Comandi: `haptics status | mute | unmute | play <pattern> [sats]`, `net
  status | net wifi save|forget|scan|connect|disconnect ...`.
- **Display DRM/KMS, Clock SNTP/RTC, Outbox NIP-46 e Sensori IIO**
  (`display_drm.go`, `clock.go`, `outbox.go`, `sensors.go`): backend DRM/KMS
  dumb-buffer (`/dev/dri/card0` con fallback su `/dev/fb0` e memoria), client
  SNTP RFC 4330 + `/dev/rtc0`, coda azioni offline firmate via NIP-46 e
  pubblicate con conferma `OK` (`outbox react|reply|vote|flush`), monitor
  sensori Linux IIO (`sensor-mgr`) per passi, battito, auto-luminosità e
  risveglio al movimento del polso collegati al bridge companion.
- **Watchdog hardware, Boot-Health e USB Gadget ConfigFS** (`watchdog.go`,
  `usb_gadget.go`): keepalive su `/dev/watchdog0` (opt-in con
  `spellbound.watchdog=1` o `boot arm` per sicurezza al Day 1) con disarm
  pulito (`'V'`) allo shutdown, contatore `boot-state.json` con safe-mode dopo
  3 boot non sani e archiviazione automatica dei crash da `/sys/fs/pstore`;
  configurazione ConfigFS USB gadget (`acm` seriale, `ecm` Ethernet USB o
  `composite`). `auto_suspend` è attivo di default (spegnerlo è temporaneo: vedi *Batteria*), ma viene inibito su
  alimentazione esterna o se manca la telemetria batteria/charger. Comandi: `boot status | mark-healthy |
  arm | pet | crashes`, `usb status | setup [acm|ecm|composite] | teardown`.
- **Multi-relay Nostr pool, Thermal Guard e `watchctl.py`** (`relay_pool.go`,
  `thermal.go`, `watchctl.py`): query/publish paralleli multi-relay con
  deduplica e backoff per relay (`relay list|add|remove|health`); monitor
  termico `thermal-mgr` su `/sys/class/thermal/thermal_zone*` con throttling
  automatico della luminosità OLED a protezione del polso; client host
  `watchctl.py` per socket Unix IPC e acquisizione seriale Day-1.
- **Preflight Day-1** (`preflight.py`): verifica offline di `adb`/`fastboot`,
  integrità SHA-256 dei 4 pacchetti stock `CP3A.260905.002`, header ELF ARM64
  nell'initramfs e header Android v4 delle immagini `trial-boot*.img`.

Per verificare i prerequisiti Day-1 e lo smoke test completo in QEMU ARM64:

```sh
python3 pixel-watch3/preflight.py
python3 pixel-watch3/qemu_os_smoke.py \
  --qemu build/pixel-watch3/qemu-root/usr/bin/qemu-system-aarch64 \
  --ld-library-path build/pixel-watch3/qemu-root/usr/lib \
  --kernel build/pixel-watch3/Image-virt \
  --initramfs build/pixel-watch3/initramfs.cpio.gz
```

Per provare una lettura in rete da Linux, indica esplicitamente il relay e
la chiave pubblica o le celle geografiche da cercare. I segnaposto vanno
sostituiti con quelli che vuoi interrogare.

```sh
build/pixel-watch3/spellbound feed 'wss://RELAY' 'NPUB'
build/pixel-watch3/spellbound notifications 'wss://RELAY' 'Outkast=NPUB' 'Mialuna=NPUB'
build/pixel-watch3/spellbound road 'wss://RELAY' u09tv
```

- **Outkast e Mialuna.** `feed` legge note pubbliche kind 1 di un autore tramite
  NIP-01. Verifica ID e firma e scarta duplicati e risultati fuori filtro.
  `notifications` è la vista al polso delle interazioni in arrivo verso le
  identità tracciate (per ora Outkast e Mialuna, indicate come `Etichetta=npub`):
  commenti (kind 1 con tag `#p`), like (reazioni kind 7, NIP-25) e zap (ricevute
  kind 9735, NIP-57, con l'importo in sat letto dal tag `description` della
  richiesta di zap). Tutti i filtri viaggiano su una sola connessione `wss`
  multiplexata in un'unica `REQ`; la connessione remota impone TLS 1.2 o
  successivo. La reazione dal polso resta una conferma locale con firma delegata
  a un signer NIP-46. [Outkast](https://github.com/Lwb89dev/outkast) ·
  [NIP-01](https://github.com/nostr-protocol/nips/blob/master/01.md) ·
  [NIP-25](https://github.com/nostr-protocol/nips/blob/master/25.md) ·
  [NIP-57](https://github.com/nostr-protocol/nips/blob/master/57.md) ·
  [NIP-46](https://github.com/nostr-protocol/nips/blob/master/46.md)
- **Roadstr.** `road` legge le segnalazioni kind 1315 per `#g` e i voti
  1316 per gli ID `#e` delle segnalazioni ricevute. La vista applica durata
  della categoria, scadenza e voti. È uno snapshot di un relay con limite di
  24 segnalazioni e 256 voti. Le svolte guidate sono un flusso separato. Il
  companion SpellboundFit ha già un parser sperimentale delle notifiche Android
  di Roadstr da cui partire per il collegamento al Pixel. [Roadstr](https://github.com/roadstrapp/roadstr-app) ·
  [Formato condiviso](https://github.com/jooray/roadbeacon/blob/main/nips/road-events.md) ·
  [Parser del companion](../android/SpellboundFit/README.md)

## Identificare il watch e aprire la recovery

| Variante | Modello | Scheda | Famiglia del firmware Google |
| --- | --- | --- | --- |
| 41 mm Wi‑Fi/Bluetooth | `GG3HH` | `helios` | `solios` |
| 45 mm Wi‑Fi/Bluetooth | `GGE4J` | `sol` | `solios` |
| 41 mm LTE | `GBDU9` | `selene` | `seluna` |
| 45 mm LTE | `GRY0E` | `luna` | `seluna` |

Le famiglie sono indicate nelle immagini Google. Gli overlay Google
contengono tutti e quattro i codici di scheda. [Modelli Google](https://support.google.com/product-documentation/answer/14945947) ·
[Immagini di fabbrica](https://developers.google.com/android/images-watch) ·
[Overlay Google](https://android.googlesource.com/kernel/devices/google/seluna/+/refs/heads/android-msm-seluna-5.15-android14-qpr3/BUILD.bazel)

1. Collega al computer il supporto di ricarica originale del Pixel Watch 3.
   In Wear OS tocca più volte il numero build per attivare le opzioni
   sviluppatore. Abilita il debug ADB via USB e autorizza il computer sul watch.
   Usa Platform Tools per ADB e Fastboot.
2. Da Wear OS, leggi build e prodotto con `python3 pixel-watch3/probe.py adb`.
   Poi entra nel bootloader con `adb reboot bootloader`. Il percorso manuale
   è tenere premuti corona e tasto laterale circa 20 secondi e, appena compare
   la G, toccare insieme i bordi in alto a sinistra e in basso a destra.
3. Esegui `python3 pixel-watch3/probe.py fastboot` dal computer. Lo script
   legge famiglia, slot, stato di sblocco e proprietà del boot. Con più
   dispositivi usa `--serial SERIAL`. I valori `null` indicano query senza
   risposta utilizzabile. `is-userspace: no` identifica Fastboot nel
   bootloader, distinto da Fastbootd.
4. Per aprire la recovery stock scorri con il tasto laterale e seleziona
   **Recovery mode** con la corona. A **No command**, tieni premuta la corona
   e scorri verso l'alto. Da qui puoi selezionare **Reboot system now** dopo
   aver verificato che il menu è accessibile.

[Recovery Google](https://support.google.com/googlepixelwatch/answer/13579198) ·
[Guida WOA a USB e Fastboot](https://github.com/WOA-Project/PixelWatch-Guides/blob/main/InstallUEFI.md)

## Wipe, prova in RAM e flash

Le due factory image e le due full OTA della build `CP3A.260905.002` di
ottobre 2026 sono scaricate e verificate con i quattro SHA‑256 pubblicati.
Gli archivi sono sotto `build/pixel-watch3/first-boot/stock/`. Confronta
la build rilevata, la regione e la famiglia prima di scegliere un
pacchetto. [Checksum](stock-cp3a.260905.002.sha256)

Le due OTA contengono lo stesso kernel Linux 6.12.69, in formato Image ARM64
4 KiB grezzo, in `boot`, con header v4, campo ramdisk vuoto e campo firma
GKI vuoto. `init_boot` contiene il ramdisk generico. Il DTB è in
`vendor_kernel_boot` insieme a un ramdisk vendor con `dwc3-msm.ko`.
Il DTB è identico nei due pacchetti e le due immagini `boot` stock
hanno footer AVB. Questi dati valgono per la build ispezionata.
[Catalogo OTA Google](https://developers.google.com/android/ota-watch)

1. Prima dello sblocco, individua una factory image e una full OTA compatibili
   con la famiglia, la build e la regione, e confronta lo SHA‑256 con quello
   pubblicato. Il ripristino tramite recovery stock usa **Apply update from
   ADB** e `adb -s SERIAL sideload PERCORSO_OTA.zip` con una OTA compatibile.
   Con Fastboot disponibile, Google pubblica anche le factory image e il
   percorso Android Flash Tool. Verifica le condizioni di versione prima di
   considerare un downgrade. [Factory image](https://developers.google.com/android/images-watch) ·
   [Full OTA](https://developers.google.com/android/ota-watch)
2. Abilita **OEM unlocking** in Wear OS. Con il dispositivo corretto in
   Fastboot, verifica che `fastboot -s SERIAL flashing get_unlock_ability`
   restituisca `1`. Quando sei pronto a cancellare i dati, il comando
   `fastboot -s SERIAL flashing unlock` richiede conferma sul watch e fa
   il wipe. **Wipe data/factory reset** in recovery è un'altra azione
   distruttiva sui dati utente. Per la sostituzione di Wear OS si conserva
   la catena di boot e il firmware delle periferiche sul dispositivo.
   [AsteroidOS](https://wiki.asteroidos.org/index.php/Seluna/solios) ·
   [Recovery Google](https://support.google.com/googlepixelwatch/answer/13579198)
3. Prova anzitutto un boot temporaneo con `fastboot -s SERIAL boot IMMAGINE`
   su un watch sbloccato. WOA documenta il trasporto con la sua UEFI sulla
   variante `luna`. Il progetto UEFI dichiara supporto anche per `selene`.
   Il file pubblico `uefi_nosb.img` di WOA per `luna` presenta header
   Android v4, zero ramdisk e un campo firma GKI di 4096 byte, come riportato
   da `unpack_bootimg`. L'accettazione dell'immagine SpellboundOS e delle
   altre varianti va verificata sul dispositivo. [Evidenza WOA](https://github.com/WOA-Project/PixelWatch-Guides) ·
   [Release UEFI](https://github.com/WOA-Project/mu_seluna_platforms/releases/tag/v0) ·
   [Formato AOSP](https://source.android.com/docs/core/architecture/bootloader/boot-image-header)
4. Arriva al flash persistente dopo una prova in RAM osservabile e la
   verifica del ritorno a Wear OS. La decisione su quali immagini scrivere
   richiede la mappa effettiva di `boot`, `init_boot`, `vendor_boot`,
   `vendor_kernel_boot`, `dtbo` e degli slot. Il primo installatore dovrà
   specificare la variante e il set di partizioni verificato, con un percorso
   di ritorno stock. La cancellazione a livello di disco romperebbe questa
   catena di recupero. GlieseOS documenta un sistema indipendente caricato
   sul Pixel Watch 3 tramite UEFI e Limine. La sua installazione usa anche
   lo slot modem inattivo. Per SpellboundOS la prima prova si concentra
   sul caricamento temporaneo via Fastboot. [GlieseOS](https://github.com/valentinbreiz/GlieseOS) ·
   [Architettura di boot AOSP](https://source.android.com/docs/core/architecture/partitions/generic-boot)

### Costruire il candidato Linux

Il candidato principale parte dal [commit Android Common 6.12.69](https://android.googlesource.com/kernel/common/+/8348ff4d333b)
identificato nei due kernel stock, con una configurazione diagnostica GKI.
Il candidato MSM parte da Google Linux 5.15.164 al tag
`android-wear-15.0.0_r0.12` (commit `3033cf168e7e`) e integra i driver
Monaco per controller USB, PHY, clock e stato di connessione. Per entrambi
l'initramfs incorporato ha la precedenza sul ramdisk esterno e il
bootloader fornisce il device tree. Questa combinazione va provata sul
modello reale. [Frammento comune](first-boot-base.config) ·
[Frammento MSM](first-boot.config) ·
[Sorgenti MSM](https://android.googlesource.com/kernel/msm/+/3033cf168e7e4cb2dd340a11595e212f42f8a9d1) ·
[Albero board](https://android.googlesource.com/kernel/devices/google/seluna/+/refs/tags/android-wear-15.0.0_r0.12/) ·
[USB Monaco](https://android.googlesource.com/kernel/msm-extra/devicetree/+/refs/tags/android-wear-15.0.0_r0.12/qcom/monaco-usb.dtsi)

Servono la toolchain LLVM per ARM64 nel `PATH`, `bc`, `bison`, `flex`,
OpenSSL e `mkbootimg` di AOSP. I sorgenti scaricati sono sotto
`build/pixel-watch3/first-boot/`. Per usare un altro checkout, imposta
`PIXEL_COMMON_SOURCE` o `PIXEL_MSM_SOURCE`.

```sh
make pixel-watch3-first-boot
make pixel-watch3-first-boot-smoke
make pixel-watch3-first-boot-msm
```

Imposta `MKBOOTIMG='python3 /percorso/a/mkbootimg.py'` se usi direttamente
il checkout AOSP.

I risultati sono `build/pixel-watch3/trial-boot.img` (6.12) e
`build/pixel-watch3/trial-boot-msm.img` (5.15). Entrambi impacchettano
`Image` grezzo in un contenitore Android v4 con campo firma GKI di
dimensione zero. Per il boot temporaneo serve il bootloader sbloccato.
Il test QEMU avvia il candidato 6.12 con l'initramfs
incorporato e verifica il riavvio. Imposta `PIXEL_SMOKE_KERNEL` al file
`build/pixel-watch3/first-boot/kernel/arch/arm64/boot/Image` per provare
il kernel MSM. Restano da provare l'accettazione dell'immagine da parte
del bootloader, il passaggio del device tree e il trasporto USB sul watch.
[mkbootimg AOSP](https://android.googlesource.com/platform/system/tools/mkbootimg/) ·
[Opzioni initramfs del ramo Google](https://android.googlesource.com/kernel/msm/+/refs/heads/android-msm-sw5100-5.15-android15-qpr2/usr/Kconfig)
