package dev.spellboundfit.store;

import java.net.URI;
import java.net.URISyntaxException;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;

/**
 * Where the phone looks on Nostr: relays (wss://) and catalogues (https://, a copy of the same signed
 * events with the files). The owner has one list for the whole app.
 */
public final class Sources {
    public static final int MAX = 10; // the native code takes no more
    public static final String CATALOG = "https://spellbound-os.github.io/store";
    public static final String DEFAULTS =
            CATALOG + "\nwss://relay.damus.io\nwss://nos.lol\nwss://relay.primal.net";

    private Sources() {}

    public static boolean isCatalog(String address) {
        return address.startsWith("https://");
    }

    /** One spelling for one address, or null if it is none. A name alone is taken for a relay. */
    public static String normalize(String typed) {
        String text = typed.trim();
        if (text.isEmpty() || text.length() > 1024) return null;
        if (!text.contains("://")) text = "wss://" + text;
        try {
            URI uri = new URI(text);
            String scheme = uri.getScheme() == null ? "" : uri.getScheme().toLowerCase(Locale.ROOT);
            String host = uri.getHost();
            if (!scheme.equals("wss") && !scheme.equals("https")) return null;
            if (host == null || !host.contains(".") || uri.getRawUserInfo() != null || uri.getRawFragment() != null) return null;
            if (scheme.equals("https") && uri.getRawQuery() != null) return null;
            String path = uri.getRawPath() == null ? "" : uri.getRawPath().replaceAll("/+$", "");
            return scheme + "://" + host.toLowerCase(Locale.ROOT) + (uri.getPort() < 0 ? "" : ":" + uri.getPort())
                    + path + (uri.getRawQuery() == null ? "" : "?" + uri.getRawQuery());
        } catch (URISyntaxException bad) {
            return null;
        }
    }

    /** Reads a saved list: one address per line. What is not an address is dropped. */
    public static List<String> parse(String saved) {
        List<String> out = new ArrayList<>();
        for (String line : saved.split("\\s+")) {
            String address = normalize(line);
            if (address != null && !out.contains(address) && out.size() < MAX) out.add(address);
        }
        return out;
    }

    /** Only the relays, or only the catalogues. */
    public static List<String> only(List<String> sources, boolean catalogs) {
        List<String> out = new ArrayList<>();
        for (String s : sources) if (isCatalog(s) == catalogs) out.add(s);
        return out;
    }

    /** What the project suggests and the owner does not have. */
    public static List<String> suggested(List<String> sources) {
        List<String> out = parse(DEFAULTS);
        out.removeAll(sources);
        return out;
    }

    /** The address as people read it. */
    public static String shown(String address) {
        return address.substring(address.indexOf("://") + 3);
    }
}
