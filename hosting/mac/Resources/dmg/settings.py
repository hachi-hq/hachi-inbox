# dmgbuild's settings for Hachi Inbox's DMG (build.sh, step 4): the app on the left, a link to /Applications on the
# right, over background.png (dmgbuild adds background@2x.png for Retina screens). The picture is light because Finder
# writes the icon names in black on any picture, in dark mode too. Its arrow runs between the two icons' places below:
# move them together. build.sh passes -D app=<the .app> -D background=<background.png>.
import os.path

app = defines["app"]  # noqa: F821 (dmgbuild's)
appname = os.path.basename(app)

format = "ULFO"
filesystem = "HFS+"
files = [app]
symlinks = {"Applications": "/Applications"}
icon = os.path.join(app, "Contents", "Resources", "AppIcon.icns")

background = defines["background"]  # noqa: F821
window_rect = ((200, 140), (640, 428))  # 400 for the picture, 28 for the title bar
default_view = "icon-view"
show_status_bar = False
show_tab_view = False
show_toolbar = False
show_pathbar = False
show_sidebar = False
show_icon_preview = False
arrange_by = None
icon_size = 112
text_size = 13
icon_locations = {appname: (170, 180), "Applications": (470, 180)}
