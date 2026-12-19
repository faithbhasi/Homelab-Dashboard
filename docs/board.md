# Board settings and layout

Everything about the overview is edited from the overview itself, so there is no separate Apps, Widgets or Board entry in the sidebar. Click **Edit overview**, then use **Add or edit apps**, **Add or edit widgets** or **Board settings** in the bar that appears.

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

Apps and widgets share one grid. In edit mode to drag a tile, pull its bottom-right corner to resize,
or focus it and use the arrow keys (Shift with the arrows resizes). A tile dropped on another pushes it down. Nothing is saved
until you press **Save layout**; **Reset to automatic** forgets all places.

The edit mode is the only page that loads a script: one first-party file, `/static/board.js`, allowed by `script-src 'self'`.
It makes no requests; it fills the Save form. Without JavaScript use **Board > Set positions with a form**
(`/board/layout`), which has number fields for column, row, width and height. System tiles keep their own Arrange page.

On a phone the same items keep their reading order and flow into the phone column count; a wide item is clamped to it.
