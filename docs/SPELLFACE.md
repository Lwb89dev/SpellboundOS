# Formato .spellface v1

Un file `.spellface` contiene un singolo oggetto JSON UTF-8. Il limite è
8.192 byte e la dimensione massima della pila è di 24 livelli. Il formato
descrive forme, testo e riferimenti a pochi dati locali. Ogni livello si
può disegnare e modificare con SpellboundFit senza scrivere JSON.

```json
{
  "version": 1,
  "name": "Ember",
  "background": 526345,
  "accent": 16736824,
  "effect": "halo",
  "layers": [
    {
      "kind": "time", "x": 500, "y": 470, "size": 630,
      "angle": 0, "color": 15921906, "style": "clean"
    },
    {
      "kind": "battery", "x": 500, "y": 690, "size": 140,
      "angle": 0, "color": 16736824, "style": "glow"
    }
  ]
}
```

I colori sono interi RGB nell'intervallo `0..16777215`.
Le posizioni sono normalizzate su una tela quadrata da 1.000 unità, con
origine in alto a sinistra e centro del quadrante in `(500,500)`. Gli elementi
sono centrati su `(x,y)` e sovrapposti nell'ordine dell'array. `size` è la
larghezza nominale in unità di tela, da 25 a 900. `angle` è la rotazione
in gradi in senso orario, da −180 a 180. La tela viene ritagliata al cerchio
fisico del display. Lo stesso file si usa a 408 e 456 pixel.

| Campo | Valori |
| --- | --- |
| `name` | 1–40 caratteri ASCII stampabili |
| `effect` | `solid`, `halo`, `grid`, `orbit` |
| `kind` | `time`, `analog`, `date`, `battery`, `steps`, `heart`, `alerts`, `label`, `circle`, `ring`, `diamond`, `line`, `pill` |
| `style` | `clean`, `glow`, `shadow` |
| `text` | Facoltativo, fino a 24 caratteri ASCII stampabili. `label` usa le maiuscole e i glifi disponibili nella font del watch. |

Ora e data provengono dall'orologio locale. Batteria, passi e frequenza
cardiaca senza dati disponibili mostrano `--`. `alerts` conta gli avvisi nella
cache locale. L'anteprima Android usa valori dimostrativi e condivide il
font bitmap con il watch.

La companion trasmette il file con il collegamento cifrato BLE v2 solo
dopo conferma. Il ricevitore pubblicizza il bit di capacità `0x10` in
`DEVICE_STATUS` e usa il tipo di trasferimento `0x20` sui frame
`MSG_CHUNK`. Limiti, CRC32 e schema vengono verificati prima di scrivere
`active.spellface` con sostituzione atomica in StateStore. Gli altri
schermi e i gesti del sistema restano raggiungibili. Il quadrante integrato
è il fallback se il file attivo è assente o non valido. La durata della
configurazione dopo il riavvio dipende dal volume di stato disponibile.

La versione 1 distribuisce un singolo file dichiarativo per la schermata
Home, con forme statiche e glifi integrati.
