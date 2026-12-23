# The Overview and its look

The Overview shows, from top to bottom: **Health** (one ring) next to **Notifications**, **Apps and bookmarks**, **Check history**, and **All systems**, which always stays last and only sorts. **Customise** has three items: **Edit layout**, **Apps and bookmarks** and **Widgets**. When an older Overview is updated to this one, the old layout is kept: **Edit layout > Layout presets > Before the update** brings it back.

The look is under **Settings > Appearance > Look and CSS**; moving a layout to another Lighthouse is under **Settings > Backup**.

- **General:** page title (header), tab title, an uploaded logo and favicon.
- **Layout:** columns on a computer (4 to 24, default 12) and on a phone (1 to 6, default 3).
- **Background:** an uploaded image with attachment, size and repeat options.
- **Colours and shape:** primary and secondary colour, item radius, item opacity.
- **Behaviour:** a switch that turns off the status probes for all apps.

Lighthouse has one user, so there is no access control on the board.

## Images are uploaded, never linked

Logo (512 KB), favicon (256 KB) and background (4 MB) must be PNG, JPEG, GIF or WebP (ICO for the favicon). SVG is refused
because it can carry script. Files are checked by their first bytes, saved in `<data>/board/` and served from Lighthouse to
signed-in browsers only. The content security policy still blocks every outside image. They are not part of the database
snapshot, so keep the data volume in your backups.

## Placing tiles and widgets

In **Edit layout**, drag a block to move it, pull its bottom-right corner to resize,
or focus it and use the arrow keys (Shift with the arrows resizes). A tile dropped on another pushes it down. Nothing is saved
until you press **Save layout**; **Reset to automatic** forgets all places.

Two first-party script files exist, both allowed by `script-src 'self'`, neither makes a request, and the pages work without them:
`/static/board.js` (edit mode only; it fills the Save form) and `/static/filter.js` (every page: it filters apps and bookmarks as you type, `/` focuses the filter box and Ctrl or Cmd with K opens the jump menu). There is no inline script. Without JavaScript use the form at
`/board/layout`, which has number fields for column, row, width and height.

On a phone the same items keep their reading order and flow into the phone column count; a wide item is clamped to it.

## Custom CSS, export and import

- **Custom CSS** (Settings > Appearance, up to 20 KB) is appended to `/board.css`, so the policy needs no change. `@import` and remote `url(...)` values are removed, and the policy blocks outside loads anyway.
- **Export** (`/board/export`) downloads apps and bookmarks (one list), widgets, positions, group layout, colours, custom CSS and appearance as one JSON file. Uploaded images and credentials are not included.
- **Import** replaces all of that from such a file. A file from an older version, with a separate bookmarks list, still works. Every value is checked the way the forms check it, and nothing changes unless the whole file is good. Settings the file carries that are not part of the layout are ignored.
