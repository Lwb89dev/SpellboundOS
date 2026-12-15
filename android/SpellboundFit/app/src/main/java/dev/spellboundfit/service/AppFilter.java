package dev.spellboundfit.service;

import java.util.Collections;
import java.util.HashSet;
import java.util.Set;

/** Which apps may send notifications to the watch: the user's choices and what happens to the rest. */
public final class AppFilter {
    final Set<String> muted;
    final Set<String> allowed;
    /** Apps the user never decided about, including those installed later. */
    final boolean others;

    public AppFilter(Set<String> muted, Set<String> allowed, boolean others) {
        this.muted = muted == null ? Collections.emptySet() : muted;
        this.allowed = allowed == null ? Collections.emptySet() : allowed;
        this.others = others;
    }

    public boolean allows(String pkg) {
        if (pkg == null || pkg.isEmpty() || muted.contains(pkg)) return false;
        return others || allowed.contains(pkg);
    }

    /** The same filter with one app switched on or off. */
    public AppFilter with(String pkg, boolean allow) {
        Set<String> off = new HashSet<>(muted);
        Set<String> on = new HashSet<>(allowed);
        off.remove(pkg);
        on.remove(pkg);
        // Only a choice that differs from the default is worth keeping.
        if (allow && !others) on.add(pkg);
        if (!allow && others) off.add(pkg);
        return new AppFilter(off, on, others);
    }
}
