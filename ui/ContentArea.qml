import QtQuick 2.15
import QtQuick.Controls 2.15
import QtQuick.Layouts 1.15

Rectangle {
    id: contentArea
    color: "#ffffff"

    // Properties
    property real scaleFactor: 2.0
    property int globalTextSize: 18
    property int globalPadding: 60
    property bool showSettingsPage: false
    property bool showBookmarksPage: false
    property string currentUrl: ""
    property string currentPageContent: "Welcome to the Gemini Browser!\n\nEnter a Gemini URL above to begin browsing."
    property bool plainText: false
    property var bookmarks: []

    // Signals
    signal urlClicked(string url, var element)
    signal certificateGenerationRequested(string commonName)
    signal certificateDeletionRequested(string fingerprint)
    signal associationDeletionRequested(string domain)
    signal certificateListRequested()
    signal associationListRequested()
    signal saveSettingsRequested(var settings)
    signal deleteBookmarkRequested(string url)
    // Distinct names from BrowserWindow's signals: a handler on a signal may
    // not call a same-named signal on itself (that recurses).
    signal knownHostListRequested()
    signal knownHostForgetRequested(string host)
    signal hostUnbypassRequested(string host)

    function unloading() {
    }

    function updateContent(content, plain) {
        plainText = plain === true
        currentPageContent = content
        // Reset scroll position to top when new content is loaded. Deferred so
        // it runs after the new content has been laid out and the flickable's
        // contentHeight reflects it.
        scrollToTop()
    }

    function scrollToTop() {
        Qt.callLater(function() {
            mainContentFlick.contentY = 0
            mainContentFlick.returnToBounds()
        })
    }

    // Move the page up (direction -1) or down (direction +1) by most of a
    // screen. The flickable is not interactive: each tap is a single jump, so
    // e-ink gets one paint per page turn instead of a continuous flick.
    function scrollByPage(direction) {
        var maxY = Math.max(0, mainContentFlick.contentHeight - mainContentFlick.height)
        var step = Math.round(mainContentFlick.height * 0.9)
        var y = Math.max(0, Math.min(maxY, mainContentFlick.contentY + direction * step))
        if (y !== mainContentFlick.contentY) {
            mainContentFlick.contentY = y
        }
    }

    function appendInlineImage(mimeType, imagePath, insertAfterElement, imageUrl) {
        // Create inline content and call ContentRenderer's appendInlineImage
        var inlineContent = "inline/" + mimeType + "\n" + imagePath
        contentRenderer.appendInlineImage(inlineContent, insertAfterElement, imageUrl)
    }

    function updateSettingsPage(settings) {
        // Update local globalPadding and globalTextSize to affect content rendering
        if (settings.padding !== undefined) {
            globalPadding = settings.padding
        }
        if (settings.textSize !== undefined) {
            globalTextSize = settings.textSize
        }
        // Update SettingsPage properties and UI fields
        if (settingsPage) {
            settingsPage.homepageUrl = settings.homepage !== undefined ? settings.homepage : ""
            settingsPage.padding = settings.padding !== undefined ? settings.padding : 30
            settingsPage.textSize = settings.textSize !== undefined ? settings.textSize : 18
            settingsPage.proxyUrl = settings.proxyUrl !== undefined ? settings.proxyUrl : ""
            settingsPage.proxyPort = settings.proxyPort !== undefined ? settings.proxyPort : 0
            // Update the UI fields with the new settings
            settingsPage.updateSettingsFields(settings)
            settingsPage.updateBypassed(settings.bypassedUrls || [])
        }
    }

    function updateCertificates(certs) {
        if (settingsPage) {
            settingsPage.updateCertificates(certs)
        }
    }

    function updateCertificateAssociations(assocs) {
        if (settingsPage) {
            settingsPage.updateAssociations(assocs)
        }
    }

    function updateKnownHosts(hosts) {
        if (settingsPage) {
            settingsPage.updateKnownHosts(hosts || {})
        }
    }

    function updateBookmarksPage(bookmarks) {
        if (bookmarksPage) {
            bookmarksPage.updateBookmarks(bookmarks)
        }
    }

    // Settings page (shown when showSettingsPage is true)
    SettingsPage {
        id: settingsPage
        anchors.fill: parent
        visible: showSettingsPage
        scaleFactor: contentArea.scaleFactor

        onBackClicked: browserWindow.showSettingsPage = false
        onSaveSettings: (settings) => {
            // Send settings to parent to forward to backend
            browserWindow.saveSettingsRequested(settings)
        }
        onGenerateCertificate: (commonName) => {
            certificateGenerationRequested(commonName)
        }
        onDeleteCertificate: (fingerprint) => {
            certificateDeletionRequested(fingerprint)
        }
        onDeleteAssociation: (domain) => {
            associationDeletionRequested(domain)
        }
        onRequestCertificateList: {
            certificateListRequested()
        }
        onRequestAssociationList: {
            associationListRequested()
        }
        onRequestKnownHosts: {
            knownHostListRequested()
        }
        onForgetKnownHost: (host) => {
            knownHostForgetRequested(host)
        }
        onUnbypassHost: (host) => {
            hostUnbypassRequested(host)
        }
    }

    // Bookmarks page (shown when showBookmarksPage is true)
    BookmarksPage {
        id: bookmarksPage
        anchors.fill: parent
        visible: showBookmarksPage
        scaleFactor: contentArea.scaleFactor
        bookmarks: contentArea.bookmarks

        onBackClicked: browserWindow.showBookmarksPage = false
        onDeleteBookmark: (url) => {
            deleteBookmarkRequested(url)
        }
        onOpenBookmark: (url) => {
            // An http(s) bookmark still needs a configured proxy; if it is
            // blocked the dialog is shown and the bookmarks page stays open
            if (!browserWindow.shouldNavigate(url)) return
            // Navigate to the bookmark URL
            browserWindow.urlChanged(url)
            // Hide bookmarks page
            browserWindow.showBookmarksPage = false
        }
    }

    // Main content area (shown when neither bookmarks nor settings page is visible).
    // Not interactive on purpose: page turns are discrete jumps via the tap
    // zones, which avoids flick animations and overscroll on e-ink.
    Flickable {
        id: mainContentFlick
        anchors.fill: parent
        anchors.leftMargin: globalPadding * scaleFactor
        anchors.rightMargin: globalPadding * scaleFactor
        anchors.topMargin: globalPadding
        anchors.bottomMargin: globalPadding
        visible: !showSettingsPage && !showBookmarksPage
        clip: true
        interactive: false
        boundsBehavior: Flickable.StopAtBounds
        contentWidth: width
        contentHeight: contentRenderer.height

        ContentRenderer {
            id: contentRenderer
            width: mainContentFlick.width
            content: contentArea.currentPageContent || "Welcome to the Gemini Browser!\n\nEnter a Gemini URL above to begin browsing."
            plainText: contentArea.plainText
            scaleFactor: contentArea.scaleFactor || 2.0
            textSize: contentArea.globalTextSize || 18
            // The page padding comes from the Flickable's side margins below;
            // elements must not add an inner gutter as well.
            padding: 0
            onUrlClicked: (url, element) => contentArea.urlClicked(url, element)
        }

        // Swipe up/down turns one page (no continuous follow, so e-ink gets a
        // single repaint). Works with finger touch and the pen (mouse events).
        DragHandler {
            id: pageSwipeHandler
            target: null
            xAxis.enabled: false
            dragThreshold: 30
            property real lastY: 0
            onActiveChanged: {
                if (active) {
                    lastY = 0
                } else {
                    if (Math.abs(lastY) >= 60) {
                        contentArea.scrollByPage(lastY < 0 ? 1 : -1)
                    }
                    lastY = 0
                }
            }
            onTranslationChanged: {
                if (active) {
                    lastY = translation.y
                }
            }
        }
    }

    // Left tap zone for the previous page, sized to the outer margin so it
    // never covers page content or links. TapHandler accepts both finger
    // touch and pen (mouse) input.
    Item {
        id: leftTapZone
        anchors.left: parent.left
        anchors.top: parent.top
        anchors.bottom: parent.bottom
        width: Math.max(40, Math.round(globalPadding * scaleFactor))
        visible: !showSettingsPage && !showBookmarksPage

        TapHandler {
            onTapped: contentArea.scrollByPage(-1)
        }
    }

    // Right tap zone for the next page.
    Item {
        id: rightTapZone
        anchors.right: parent.right
        anchors.top: parent.top
        anchors.bottom: parent.bottom
        width: Math.max(40, Math.round(globalPadding * scaleFactor))
        visible: !showSettingsPage && !showBookmarksPage

        TapHandler {
            onTapped: contentArea.scrollByPage(1)
        }
    }
}
