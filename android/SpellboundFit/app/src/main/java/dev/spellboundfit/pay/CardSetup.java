package dev.spellboundfit.pay;

import java.net.URI;
import java.net.URISyntaxException;
import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.util.Locale;

/**
 * The link with which a wallet service gives out a Bolt Card, and its answer. No Android here: the self-test
 * runs it. Services: LNbits (Bolt Cards), BTCPay Server and others that open boltcard://program?url=…
 */
public final class CardSetup {
    private CardSetup() {}

    /** The https address to ask for the keys, from a boltcard:// link or as pasted; null if it is not one. */
    public static String address(String pasted) {
        String text = pasted.trim();
        try {
            if (text.toLowerCase(Locale.ROOT).startsWith("boltcard://")) {
                URI link = new URI(text);
                if (!"program".equalsIgnoreCase(link.getHost()) || link.getRawQuery() == null) return null;
                text = "";
                for (String part : link.getRawQuery().split("&")) {
                    if (part.startsWith("url=")) text = URLDecoder.decode(part.substring(4), "UTF-8");
                }
            }
            URI at = new URI(text);
            boolean ok = "https".equalsIgnoreCase(at.getScheme()) && at.getHost() != null && at.getRawUserInfo() == null;
            return ok ? at.toASCIIString() : null;
        } catch (URISyntaxException | IllegalArgumentException | java.io.UnsupportedEncodingException notALink) {
            return null;
        }
    }

    public static String host(String address) {
        return URI.create(address).getHost();
    }

    /** The lnurlw:// link of the card, as the watch wants it; null if the answer holds something else. */
    public static String link(String given) {
        int at = given.indexOf("://");
        if (at < 0) return null;
        String scheme = given.substring(0, at).toLowerCase(Locale.ROOT);
        if (!scheme.equals("lnurlw") && !scheme.equals("https")) return null;
        String link = "lnurlw" + given.substring(at);
        return link.getBytes(StandardCharsets.UTF_8).length <= 190 ? link : null;
    }
}
