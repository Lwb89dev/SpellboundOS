package dev.spellboundfit.service;

import android.Manifest;
import android.app.Notification;
import android.app.Person;
import android.content.Context;
import android.content.pm.PackageManager;
import android.database.Cursor;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.provider.ContactsContract;

import java.util.ArrayList;

/**
 * The saved name of who calls. Dialers may put the bare number in a call's
 * notification; with the contacts permission it is looked up on the phone,
 * and only the name of that one contact is read.
 */
final class ContactNames {
    private ContactNames() {}

    /** The title to show for a call: the contact's name, or the title as it came. */
    static String forCall(Context context, String title, Bundle extras) {
        String shown = title == null ? "" : title;
        boolean unnamed = shown.trim().isEmpty();
        if (!unnamed && !CallerNumber.looksLikeNumber(shown)) return shown; // already a name
        if (context.checkSelfPermission(Manifest.permission.READ_CONTACTS) != PackageManager.PERMISSION_GRANTED) {
            return shown;
        }
        String number = unnamed ? numberOf(extras) : CallerNumber.clean(shown);
        String name = number == null ? null : lookup(context, number);
        if (name == null && !unnamed) {
            String other = numberOf(extras); // the title may be shortened or formatted
            if (other != null && !other.equals(number)) name = lookup(context, other);
        }
        return name == null ? shown : name;
    }

    private static String lookup(Context context, String number) {
        Uri uri = Uri.withAppendedPath(ContactsContract.PhoneLookup.CONTENT_FILTER_URI, Uri.encode(number));
        try (Cursor c = context.getContentResolver().query(uri,
                new String[]{ContactsContract.PhoneLookup.DISPLAY_NAME}, null, null, null)) {
            if (c == null || !c.moveToFirst()) return null;
            String name = c.getString(0);
            return name == null || name.trim().isEmpty() ? null : name;
        } catch (RuntimeException unavailable) {
            return null; // no provider, or the permission was just taken away
        }
    }

    /** The "tel:" address of the caller, from the people of the notification. */
    @SuppressWarnings("deprecation")
    private static String numberOf(Bundle extras) {
        if (Build.VERSION.SDK_INT < 28) return null;
        ArrayList<Person> people = new ArrayList<>();
        ArrayList<Person> list = extras.getParcelableArrayList(Notification.EXTRA_PEOPLE_LIST);
        if (list != null) people.addAll(list);
        Object caller = extras.get("android.callPerson");
        if (caller instanceof Person) people.add((Person) caller);
        for (Person p : people) {
            if (p == null || p.getUri() == null) continue;
            Uri uri = Uri.parse(p.getUri());
            if ("tel".equalsIgnoreCase(uri.getScheme())) return CallerNumber.clean(uri.getSchemeSpecificPart());
        }
        return null;
    }
}
