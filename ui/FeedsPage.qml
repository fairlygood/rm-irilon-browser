import QtQuick 2.15
import QtQuick.Controls 2.15
import QtQuick.Layouts 1.15
import xofm.libs.epaper 1.0 // xochitl's e-ink refresh-mode helper (stubbed on PC)

Rectangle {
    id: feedsPage
    color: "#ffffff"

    property real scaleFactor: 2
    property var feeds: []
    property var entries: []
    property int totalUnread: 0
    property bool refreshing: false
    property int selectedFeedId: 0
    property string selectedFeedTitle: ""
    property string entriesError: ""
    property real globalPadding: 60
    property int globalTextSize: 18
    // In-feed reader state (entry opened inside the Feeds page)
    property bool viewingEntry: false
    property string entryUrl: ""
    property string entryTitle: ""
    property string entryContent: ""
    property string entryBaseUrl: ""
    property string entryError: ""
    property bool entryLoading: false

    signal backClicked()
    signal feedsRequested()
    signal refreshRequested()
    signal entriesRequested(int id)
    signal entryRequested(int feedId, string url)
    signal entryLinkActivated(string url)
    signal markReadRequested(int feedId, string url)
    signal markAllReadRequested(int feedId)

    onVisibleChanged: {
        if (visible && selectedFeedId !== 0 && !viewingEntry) {
            entriesRequested(selectedFeedId)
        }
    }

    function updateFeeds(response) {
        if (!response) return
        feeds = response.feeds || []
        totalUnread = response.totalUnread || 0
        refreshing = response.refreshing === true
        if (selectedFeedId !== 0) {
            for (var i = 0; i < feeds.length; i++) {
                if (feeds[i].id === selectedFeedId) {
                    selectedFeedTitle = feeds[i].title || feeds[i].url
                }
            }
        }
    }

    function updateEntries(response) {
        if (!response || response.id !== selectedFeedId) return
        entries = response.entries || []
        entriesError = response.error || ""
        if (response.title) selectedFeedTitle = response.title
    }

    function openFeed(feed) {
        selectedFeedId = feed.id
        selectedFeedTitle = feed.title || feed.url
        entries = []
        entriesError = ""
        entriesRequested(feed.id)
    }

    function goBack() {
        if (viewingEntry) {
            viewingEntry = false
            entryContent = ""
            entryError = ""
            entryLoading = false
            entriesRequested(selectedFeedId)
            return
        }
        if (selectedFeedId !== 0) {
            selectedFeedId = 0
            entries = []
            entriesError = ""
            feedsRequested()
        } else {
            backClicked()
        }
    }

    function scrollEntryToTop() {
        Qt.callLater(function() {
            entryFlick.contentY = 0
            entryFlick.returnToBounds()
        })
    }

    function updateEntry(response) {
        if (!response || response.id !== selectedFeedId || !viewingEntry) return
        if (response.url && response.url !== entryUrl) return
        entryLoading = false
        if (response.success) {
            entryError = ""
            entryContent = response.content || ""
            entryBaseUrl = response.baseUrl || entryUrl
            if (response.title) entryTitle = response.title
            scrollEntryToTop()
        } else {
            entryContent = ""
            entryError = response.error || "Couldn't open this entry."
        }
    }

    function resolveEntryUrl(url) {
        if (!url) return url
        if (url.indexOf("//") === 0) {
            var pm = entryBaseUrl.match(/^([a-zA-Z]+):\/\//)
            return (pm ? pm[1] : "gemini") + ":" + url
        }
        if (/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(url)) return url
        var base = entryBaseUrl.split(/[?#]/)[0]
        if (url.charAt(0) === "/") {
            var pe = base.indexOf("://")
            if (pe > 0) {
                var de = base.indexOf("/", pe + 3)
                return (de > 0 ? base.substring(0, de) : base) + url
            }
            return base + url
        }
        var slash = base.lastIndexOf("/")
        if (slash > 8 && !base.endsWith("/")) base = base.substring(0, slash + 1)
        if (!base.endsWith("/")) base += "/"
        return base + url
    }

    function handleEntryLink(url) {
        if (!url) return
        var resolved = resolveEntryUrl(url)
        entryLinkActivated(resolved)
    }

    function retryEntry() {
        if (!entryUrl) return
        entryContent = ""
        entryError = ""
        entryLoading = true
        entryRequested(selectedFeedId, entryUrl)
    }

    function openEntryInBrowser() {
        if (entryUrl) entryLinkActivated(entryUrl)
    }

    function typeLabel(type) {
        if (type === "headings") return "Headings"
        if (type === "tinylog") return "Tinylog"
        if (type === "autodetect") return "Auto"
        return "Gemini feed"
    }

    function hostOf(url) {
        var m = url && url.match(/^[a-z0-9+.-]+:\/\/([^\/?#]+)/i)
        return m ? m[1] : url
    }

    function dateLabel(posted) {
        if (!posted) return ""
        var d = new Date(posted * 1000)
        return d.toISOString().slice(0, 10)
    }

    function openEntry(entry) {
        var url = entry.url || ""
        if (url.indexOf("gemini://") !== 0) {
            // Non-Gemini entry: mark read and open it in the browser instead.
            markReadRequested(selectedFeedId, url)
            entryLinkActivated(url)
            return
        }
        entryUrl = url
        entryTitle = entry.title || ""
        entryContent = ""
        entryBaseUrl = ""
        entryError = ""
        entryLoading = true
        viewingEntry = true
        entryRequested(selectedFeedId, url)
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
                    onClicked: feedsPage.goBack()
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
                    elide: Text.ElideRight
                    text: feedsPage.viewingEntry
                          ? feedsPage.entryTitle
                          : (feedsPage.selectedFeedId !== 0 ? feedsPage.selectedFeedTitle : "Feeds")
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(16 * scaleFactor)
                    color: "#000000"
                }

                Text {
                    visible: feedsPage.selectedFeedId === 0 && !feedsPage.viewingEntry
                    text: feedsPage.totalUnread > 0
                          ? (feedsPage.totalUnread + " unread")
                          : (feedsPage.feeds.length + (feedsPage.feeds.length === 1 ? " feed" : " feeds"))
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(12 * scaleFactor)
                    color: "#555555"
                    Layout.alignment: Qt.AlignVCenter
                }

                Button {
                    visible: feedsPage.selectedFeedId !== 0 && !feedsPage.viewingEntry
                    text: "Mark all read"
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(12 * scaleFactor)
                    padding: 8 * scaleFactor
                    leftPadding: 12 * scaleFactor
                    rightPadding: 12 * scaleFactor
                    implicitHeight: 36 * scaleFactor
                    background: Rectangle {
                        color: "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                    }
                    onClicked: feedsPage.markAllReadRequested(feedsPage.selectedFeedId)
                }

                Button {
                    visible: !feedsPage.viewingEntry
                    Layout.preferredWidth: 36 * scaleFactor
                    Layout.preferredHeight: 36 * scaleFactor
                    Layout.alignment: Qt.AlignVCenter
                    padding: 8 * scaleFactor
                    background: Rectangle {
                        color: "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                    }
                    onClicked: feedsPage.refreshRequested()
                    contentItem: Image {
                        anchors.centerIn: parent
                        width: 16 * scaleFactor
                        height: 16 * scaleFactor
                        source: "qrc:/ui/sync.svg"
                        fillMode: Image.PreserveAspectFit
                        opacity: feedsPage.refreshing ? 0.35 : 0.75
                    }
                }
            }
        }

        // Content (feed list / entries): tuned Flickable + ScreenModeItem for
        // smooth e-ink scrolling, same as the page reader.
        ScreenModeItem {
            id: feedsMode
            visible: !feedsPage.viewingEntry
            Layout.fillWidth: true
            Layout.fillHeight: true
            mode: (feedsFlick.moving || feedsFlick.flicking)
                  ? ScreenModeItem.Animation
                  : ScreenModeItem.Content

            Flickable {
                id: feedsFlick
                anchors.fill: parent
                clip: true
                interactive: true
                flickableDirection: Flickable.VerticalFlick
                boundsBehavior: Flickable.StopAtBounds
                flickDeceleration: 2500
                maximumFlickVelocity: 2500
                contentWidth: width
                contentHeight: feedsList.height

            Column {
                id: feedsList
                width: feedsFlick.width
                spacing: 8 * scaleFactor
                leftPadding: 20 * scaleFactor
                rightPadding: 20 * scaleFactor
                topPadding: 16 * scaleFactor
                bottomPadding: 24 * scaleFactor

                Item { height: 1; width: 1 }

                // Feeds list
                Text {
                    visible: feedsPage.selectedFeedId === 0 && feedsPage.feeds.length === 0
                    width: feedsPage.width - 40 * feedsPage.scaleFactor
                    topPadding: 30 * feedsPage.scaleFactor
                    horizontalAlignment: Text.AlignHCenter
                    text: "No feed subscriptions yet.\nOpen a page, tap the info button, and choose Subscribe."
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(13 * feedsPage.scaleFactor)
                    color: "#666666"
                    wrapMode: Text.WordWrap
                    lineHeight: 1.4
                }

                Repeater {
                    visible: feedsPage.selectedFeedId === 0
                    model: feedsPage.feeds

                    Rectangle {
                        visible: feedsPage.selectedFeedId === 0
                        width: feedsPage.width - 40 * feedsPage.scaleFactor
                        height: 66 * feedsPage.scaleFactor
                        color: "#ffffff"
                        border.color: "#000000"
                        border.width: 1
                        radius: 4 * feedsPage.scaleFactor

                        MouseArea {
                            anchors.fill: parent
                            onClicked: feedsPage.openFeed(modelData)
                        }

                        Row {
                            anchors.fill: parent
                            anchors.leftMargin: 16 * feedsPage.scaleFactor
                            anchors.rightMargin: 14 * feedsPage.scaleFactor
                            spacing: 10 * feedsPage.scaleFactor

                            Column {
                                width: parent.width - (90 * feedsPage.scaleFactor)
                                anchors.verticalCenter: parent.verticalCenter
                                spacing: 3 * feedsPage.scaleFactor

                                Text {
                                    width: parent.width
                                    elide: Text.ElideRight
                                    text: modelData.title || modelData.url
                                    font.family: "Maple Mono"
                                    font.pixelSize: Math.round(14 * feedsPage.scaleFactor)
                                    font.bold: true
                                    color: "#000000"
                                }

                                Text {
                                    width: parent.width
                                    elide: Text.ElideRight
                                    text: feedsPage.typeLabel(modelData.type) + " · "
                                          + (modelData.error && modelData.error.length > 0
                                             ? modelData.error
                                             : feedsPage.hostOf(modelData.url))
                                    font.family: "Maple Mono"
                                    font.pixelSize: Math.round(11 * feedsPage.scaleFactor)
                                    color: "#555555"
                                }
                            }

                            Text {
                                anchors.verticalCenter: parent.verticalCenter
                                text: modelData.unread > 0
                                      ? (modelData.unread + " unread")
                                      : (modelData.total > 0 ? "read" : "")
                                font.family: "Maple Mono"
                                font.pixelSize: Math.round(11 * feedsPage.scaleFactor)
                                font.bold: modelData.unread > 0
                                color: modelData.unread > 0 ? "#000000" : "#777777"
                            }
                        }
                    }
                }

                // Entries list
                Text {
                    visible: feedsPage.selectedFeedId !== 0 && feedsPage.entries.length === 0
                    width: feedsPage.width - 40 * feedsPage.scaleFactor
                    topPadding: 30 * feedsPage.scaleFactor
                    horizontalAlignment: Text.AlignHCenter
                    text: feedsPage.entriesError.length > 0
                          ? feedsPage.entriesError
                          : "No entries yet. Tap refresh to fetch this feed."
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(13 * feedsPage.scaleFactor)
                    color: "#666666"
                    wrapMode: Text.WordWrap
                    lineHeight: 1.4
                }

                Repeater {
                    visible: feedsPage.selectedFeedId !== 0
                    model: feedsPage.entries

                    Rectangle {
                        visible: feedsPage.selectedFeedId !== 0
                        width: feedsPage.width - 40 * feedsPage.scaleFactor
                        height: Math.max(56 * feedsPage.scaleFactor,
                                         entryTitle.implicitHeight + entryDate.implicitHeight + 26 * feedsPage.scaleFactor)
                        color: "#ffffff"
                        border.color: "#000000"
                        border.width: 1
                        radius: 4 * feedsPage.scaleFactor

                        MouseArea {
                            anchors.fill: parent
                            onClicked: feedsPage.openEntry(modelData)
                        }

                        Column {
                            anchors.left: parent.left
                            anchors.right: parent.right
                            anchors.leftMargin: 16 * feedsPage.scaleFactor
                            anchors.rightMargin: 14 * feedsPage.scaleFactor
                            anchors.verticalCenter: parent.verticalCenter
                            spacing: 2 * feedsPage.scaleFactor

                            Text {
                                id: entryTitle
                                width: parent.width
                                elide: Text.ElideRight
                                text: (modelData.unread ? "● " : "") + modelData.title
                                font.family: "Maple Mono"
                                font.pixelSize: Math.round(13 * feedsPage.scaleFactor)
                                font.bold: modelData.unread
                                color: "#000000"
                            }

                            Text {
                                id: entryDate
                                width: parent.width
                                text: feedsPage.dateLabel(modelData.posted)
                                font.family: "Maple Mono"
                                font.pixelSize: Math.round(11 * feedsPage.scaleFactor)
                                color: "#555555"
                            }
                        }
                    }
                }
            }
            }
        }

        // In-feed entry reader: the entry renders inside the Feeds page; links
        // open in the browser and Back returns here.
        Item {
            Layout.fillWidth: true
            Layout.fillHeight: true
            visible: feedsPage.viewingEntry

            ScreenModeItem {
                anchors.fill: parent
                anchors.leftMargin: feedsPage.globalPadding * feedsPage.scaleFactor
                anchors.rightMargin: feedsPage.globalPadding * feedsPage.scaleFactor
                anchors.topMargin: feedsPage.globalPadding
                anchors.bottomMargin: feedsPage.globalPadding
                mode: (entryFlick.moving || entryFlick.flicking)
                      ? ScreenModeItem.Animation
                      : ScreenModeItem.Content

                Flickable {
                    id: entryFlick
                    anchors.fill: parent
                    visible: !feedsPage.entryLoading && feedsPage.entryError === "" && feedsPage.entryContent !== ""
                    clip: true
                    interactive: true
                    flickableDirection: Flickable.VerticalFlick
                    boundsBehavior: Flickable.StopAtBounds
                    flickDeceleration: 2500
                    maximumFlickVelocity: 2500
                    contentWidth: width
                    contentHeight: entryRenderer.height

                    ContentRenderer {
                        id: entryRenderer
                        width: entryFlick.width
                        content: feedsPage.entryContent
                        plainText: false
                        scaleFactor: feedsPage.scaleFactor
                        textSize: feedsPage.globalTextSize
                        padding: 0
                        onUrlClicked: (url, element) => feedsPage.handleEntryLink(url)
                    }
                }
            }

            Text {
                anchors.centerIn: parent
                visible: feedsPage.entryLoading
                text: "Loading…"
                font.family: "Maple Mono"
                font.pixelSize: Math.round(14 * feedsPage.scaleFactor)
                color: "#555555"
            }

            Column {
                visible: !feedsPage.entryLoading && feedsPage.entryError !== ""
                anchors.centerIn: parent
                width: parent.width - 80 * feedsPage.scaleFactor
                spacing: 16 * feedsPage.scaleFactor

                Text {
                    width: parent.width
                    horizontalAlignment: Text.AlignHCenter
                    text: feedsPage.entryError
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(13 * feedsPage.scaleFactor)
                    color: "#000000"
                    wrapMode: Text.WordWrap
                    lineHeight: 1.3
                }

                Row {
                    anchors.horizontalCenter: parent.horizontalCenter
                    spacing: 12 * feedsPage.scaleFactor

                    Button {
                        text: "Retry"
                        font.family: "Maple Mono"
                        font.pixelSize: Math.round(13 * feedsPage.scaleFactor)
                        padding: 10 * feedsPage.scaleFactor
                        leftPadding: 18 * feedsPage.scaleFactor
                        rightPadding: 18 * feedsPage.scaleFactor
                        implicitHeight: 36 * feedsPage.scaleFactor
                        background: Rectangle {
                            color: "#ffffff"
                            border.color: "#000000"
                            border.width: 2
                            radius: 4 * feedsPage.scaleFactor
                        }
                        onClicked: feedsPage.retryEntry()
                    }

                    Button {
                        text: "Open in browser"
                        font.family: "Maple Mono"
                        font.pixelSize: Math.round(13 * feedsPage.scaleFactor)
                        padding: 10 * feedsPage.scaleFactor
                        leftPadding: 18 * feedsPage.scaleFactor
                        rightPadding: 18 * feedsPage.scaleFactor
                        implicitHeight: 36 * feedsPage.scaleFactor
                        background: Rectangle {
                            color: "#ffffff"
                            border.color: "#000000"
                            border.width: 2
                            radius: 4 * feedsPage.scaleFactor
                        }
                        onClicked: feedsPage.openEntryInBrowser()
                    }
                }
            }
        }
    }
}
