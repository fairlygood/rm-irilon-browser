import QtQuick 2.15
import QtQuick.Controls 2.15
import QtQuick.Layouts 1.15
import xofm.libs.epaper 1.0 // xochitl's e-ink refresh-mode helper (stubbed on PC)

Rectangle {
    id: bookmarksPage
    color: "#ffffff"

    // Properties
    property real scaleFactor: 2
    property var bookmarks: []
    property var expandedFolders: ({})
    property int totalSites: 0
    property int totalFolders: 0
    property var syncStatus: ({})
    property bool syncPending: false
    property string syncNotice: ""
    property bool syncNoticeError: false

    // Signals
    signal backClicked()
    signal editBookmarkRequested(var bookmark)
    signal openBookmark(string url)
    signal addFolderRequested()
    signal openFeeds()
    signal syncNow()

    function updateSyncStatus(status) {
        syncStatus = status || ({})
        if (!syncPending) return
        var st = syncStatus || ({})
        if (st.syncing === true) return
        syncPending = false
        var state = st.state || ({})
        if ((state.lastError && state.lastError.length > 0) ||
                (st.untrustedFingerprint && st.untrustedFingerprint.length > 0)) {
            syncNotice = "Sync failed"
            syncNoticeError = true
            syncNoticeTimer.stop()
        } else {
            syncNotice = "Synced"
            syncNoticeError = false
            syncNoticeTimer.restart()
        }
    }

    function beginSync() {
        if (syncPending) return
        syncPending = true
        syncNotice = "Syncing..."
        syncNoticeError = false
        syncNoticeTimer.stop()
        syncNow()
    }

    Timer {
        id: syncNoticeTimer
        interval: 3500
        repeat: false
        onTriggered: {
            bookmarksPage.syncNotice = ""
            bookmarksPage.syncNoticeError = false
        }
    }

    function syncConfigured() {
        var st = syncStatus || ({})
        return st.serverValid === true && st.identityValid === true &&
               st.server !== undefined && st.server.length > 0
    }

    function unloading() {
    }

    // Update the bookmarks list. Skipping no-op updates avoids rebuilding the
    // (still visible) list when the page is reopened with unchanged data.
    function updateBookmarks(list) {
        list = list || []
        if (JSON.stringify(list) === JSON.stringify(bookmarks)) {
            return
        }
        bookmarks = list
    }

    function folderKeyFor(rec, depth) {
        if (rec.id)
            return "id:" + rec.id
        return "k:" + (rec.url || rec.title || "") + ":" + depth
    }

    // Rebuild the flattened visible list from the bookmarks array: roots first
    // (parent 0 or unknown parent), children under their folder, sorted by
    // Lagrange order then title. Folders collapse/expand via expandedFolders.
    function rebuild() {
        var records = bookmarks || []
        var byId = {}
        for (var i = 0; i < records.length; i++) {
            if (records[i].id)
                byId[String(records[i].id)] = records[i]
        }
        var children = {}
        for (var j = 0; j < records.length; j++) {
            var rec = records[j]
            var pid = 0
            if (rec.parent && byId[String(rec.parent)] && String(rec.parent) !== String(rec.id))
                pid = rec.parent
            var key = String(pid)
            if (!children[key])
                children[key] = []
            children[key].push(rec)
        }
        for (var k in children) {
            children[k].sort(function(a, b) {
                var ao = a.order || 0
                var bo = b.order || 0
                if (ao !== bo)
                    return ao - bo
                var af = (a.isFolder === true || !a.url) ? 0 : 1
                var bf = (b.isFolder === true || !b.url) ? 0 : 1
                if (af !== bf)
                    return af - bf
                return String(a.title || "").toLowerCase().localeCompare(String(b.title || "").toLowerCase())
            })
        }
        bookmarkModel.clear()
        totalSites = 0
        totalFolders = 0
        for (var n = 0; n < records.length; n++) {
            if (records[n].isFolder === true || !records[n].url)
                totalFolders++
            else
                totalSites++
        }
        appendLevel(children, 0, 0)
    }

    function appendLevel(children, parentKey, depth) {
        var list = children[String(parentKey)] || []
        for (var i = 0; i < list.length; i++) {
            var rec = list[i]
            var isFolder = rec.isFolder === true || !rec.url
            var key = folderKeyFor(rec, depth)
            var kids = children[String(rec.id)] || []
            var expanded = isFolder && expandedFolders[key] === true
            bookmarkModel.append({
                "bmId": rec.id || 0,
                "title": rec.title || "Untitled",
                "url": rec.url || "",
                "isFolder": isFolder,
                "depth": depth,
                "expanded": expanded,
                "childCount": kids.length,
                "folderKey": key
            })
            if (isFolder && expanded)
                appendLevel(children, String(rec.id), depth + 1)
        }
    }

    function requestEdit(id) {
        for (var i = 0; i < bookmarks.length; i++) {
            if (bookmarks[i].id === id) {
                var rec = bookmarks[i]
                editBookmarkRequested({
                    "id": rec.id || 0,
                    "title": rec.title || "",
                    "url": rec.url || "",
                    "isFolder": rec.isFolder === true || !rec.url,
                    "parent": rec.parent || 0
                })
                return
            }
        }
    }

    function toggleFolder(key) {
        var copy = {}
        for (var k in expandedFolders)
            copy[k] = expandedFolders[k]
        copy[key] = !(expandedFolders[key] === true)
        expandedFolders = copy
        rebuild()
    }

    // Any change to `bookmarks` rebuilds the visible model.
    onBookmarksChanged: rebuild()

    ListModel {
        id: bookmarkModel
    }

    ColumnLayout {
        anchors.fill: parent
        spacing: 0

        // Header
        Rectangle {
            Layout.fillWidth: true
            height: Math.round(60 * scaleFactor)
            color: "#f8f9fa"
            border.color: "#000000"
            border.width: 2

            RowLayout {
                anchors.fill: parent
                anchors.margins: Math.round(10 * scaleFactor)
                spacing: Math.round(10 * scaleFactor)

                Button {
                    Layout.preferredWidth: 36 * scaleFactor
                    Layout.preferredHeight: 36 * scaleFactor
                    Layout.alignment: Qt.AlignVCenter
                    padding: 8 * scaleFactor
                    background: Rectangle {
                        color: "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                    }
                    onClicked: backClicked()
                    contentItem: Image {
                        anchors.centerIn: parent
                        width: 16 * scaleFactor
                        height: 16 * scaleFactor
                        source: "qrc:/ui/arrow-left.svg"
                        fillMode: Image.PreserveAspectFit
                        opacity: 0.7
                    }
                }

                Text {
                    Layout.fillWidth: true
                    text: "Bookmarks"
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(16 * scaleFactor)
                    color: "#000000"
                }

                Text {
                    text: bookmarksPage.syncNotice !== ""
                          ? bookmarksPage.syncNotice
                          : (totalSites + (totalSites === 1 ? " site" : " sites")
                             + (totalFolders > 0 ? " · " + totalFolders + (totalFolders === 1 ? " folder" : " folders") : ""))
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(12 * scaleFactor)
                    font.bold: bookmarksPage.syncNotice !== ""
                    color: bookmarksPage.syncNotice !== ""
                           ? (bookmarksPage.syncNoticeError ? "#b00000" : "#000000")
                           : "#555555"
                    Layout.alignment: Qt.AlignVCenter
                }

                Button {
                    id: feedsButton
                    Layout.preferredWidth: 36 * scaleFactor
                    Layout.preferredHeight: 36 * scaleFactor
                    Layout.alignment: Qt.AlignVCenter
                    padding: 8 * scaleFactor
                    background: Rectangle {
                        color: "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                    }
                    onClicked: bookmarksPage.openFeeds()
                    contentItem: Image {
                        anchors.centerIn: parent
                        width: 16 * scaleFactor
                        height: 16 * scaleFactor
                        source: "qrc:/ui/rss.svg"
                        fillMode: Image.PreserveAspectFit
                        opacity: 0.75
                    }
                }

                Button {
                    id: addFolderButton
                    Layout.preferredWidth: 36 * scaleFactor
                    Layout.preferredHeight: 36 * scaleFactor
                    Layout.alignment: Qt.AlignVCenter
                    padding: 8 * scaleFactor
                    background: Rectangle {
                        color: "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                    }
                    onClicked: bookmarksPage.addFolderRequested()
                    contentItem: Image {
                        anchors.centerIn: parent
                        width: 16 * scaleFactor
                        height: 16 * scaleFactor
                        source: "qrc:/ui/folder-plus.svg"
                        fillMode: Image.PreserveAspectFit
                        opacity: 0.75
                    }
                }

                Button {
                    id: syncButton
                    enabled: bookmarksPage.syncConfigured() && !bookmarksPage.syncPending &&
                             !(bookmarksPage.syncStatus && bookmarksPage.syncStatus.syncing === true)
                    opacity: enabled ? 1.0 : 0.35
                    Layout.preferredWidth: 36 * scaleFactor
                    Layout.preferredHeight: 36 * scaleFactor
                    Layout.alignment: Qt.AlignVCenter
                    padding: 8 * scaleFactor
                    background: Rectangle {
                        color: "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                    }
                    onClicked: bookmarksPage.beginSync()
                    contentItem: Image {
                        anchors.centerIn: parent
                        width: 16 * scaleFactor
                        height: 16 * scaleFactor
                        source: "qrc:/ui/sync.svg"
                        fillMode: Image.PreserveAspectFit
                        opacity: 0.75
                    }
                }
            }
        }

        // Bookmarks list: interactive Flickable wrapped in ScreenModeItem so
        // e-ink uses fast partial updates while dragging and a full repaint
        // once settled; StopAtBounds avoids rubber-band overscroll.
        ScreenModeItem {
            id: bookmarksMode
            Layout.fillWidth: true
            Layout.fillHeight: true
            mode: (bookmarksFlick.moving || bookmarksFlick.flicking)
                  ? ScreenModeItem.Animation
                  : ScreenModeItem.Content

            Flickable {
                id: bookmarksFlick
                anchors.fill: parent
                clip: true
                interactive: true
                flickableDirection: Flickable.VerticalFlick
                boundsBehavior: Flickable.StopAtBounds
                flickDeceleration: 2500
                maximumFlickVelocity: 2500
                contentWidth: width
                contentHeight: bookmarksList.height

            Column {
                id: bookmarksList
                width: bookmarksFlick.width
                spacing: 8 * scaleFactor
                leftPadding: 20 * scaleFactor
                rightPadding: 20 * scaleFactor
                topPadding: 16 * scaleFactor
                bottomPadding: 24 * scaleFactor

                Item {
                    height: 1
                    width: 1
                }

                Text {
                    width: bookmarksPage.width - 40 * bookmarksPage.scaleFactor
                    visible: bookmarkModel.count === 0
                    topPadding: 30 * bookmarksPage.scaleFactor
                    horizontalAlignment: Text.AlignHCenter
                    text: "No bookmarks yet.\nTap the bookmark icon on a page to save it here."
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(13 * bookmarksPage.scaleFactor)
                    color: "#666666"
                    wrapMode: Text.WordWrap
                    lineHeight: 1.4
                }

                Repeater {
                    model: bookmarkModel

                    delegate: Item {
                        id: bookmarkRow
                        width: bookmarksPage.width - 40 * bookmarksPage.scaleFactor
                        height: bookmarkItem.height

                        // Indent the whole row (card, text and button) per depth so
                        // folder hierarchy is visually obvious.
                        BookmarkItem {
                            id: bookmarkItem
                            x: model.depth * 28 * bookmarksPage.scaleFactor
                            width: bookmarkRow.width - x
                            scaleFactor: bookmarksPage.scaleFactor
                            depth: model.depth
                            bookmarkId: model.bmId
                            bookmarkTitle: model.title
                            bookmarkUrl: model.url
                            isFolder: model.isFolder
                            expanded: model.expanded
                            childCount: model.childCount
                            folderKey: model.folderKey

                            onOpenClicked: (u) => bookmarksPage.openBookmark(u)
                            onEditClicked: (id) => bookmarksPage.requestEdit(id)
                            onToggleClicked: (key) => bookmarksPage.toggleFolder(key)
                        }
                    }
                }
            }
            }
        }
    }
}
