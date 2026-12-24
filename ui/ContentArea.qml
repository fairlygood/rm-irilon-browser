import QtQuick 2.15
import QtQuick.Controls 2.15
import QtQuick.Layouts 1.15
import xofm.libs.epaper 1.0 // xochitl's e-ink refresh-mode helper (stubbed on PC)

Rectangle {
    id: contentArea
    color: "#ffffff"

    // Properties
    property real scaleFactor: 2.0
    property int globalTextSize: 18
    property int globalPadding: 60
    property bool showSettingsPage: false
    property bool showBookmarksPage: false
    property bool showFeedsPage: false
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
    signal syncStatusRequested()
    signal syncNowRequested()
    signal editBookmarkRequested(var bookmark)
    signal trustSyncServer()
    signal addFolderRequested()
    signal openFeedsRequested()
    signal feedsListRequested()
    signal feedsRefreshRequested()
    signal feedEntriesRequested(int feedId)
    signal feedEntryRequested(int feedId, string url)
    signal feedLinkRequested(string url, int feedId)
    signal feedMarkReadRequested(var payload)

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

    function updateBookmarksPage(bookmarks) {
        if (bookmarksPage) {
            bookmarksPage.updateBookmarks(bookmarks)
        }
    }

    function updateFeeds(response) {
        if (feedsPage) feedsPage.updateFeeds(response)
    }

    function updateFeedEntries(response) {
        if (feedsPage) feedsPage.updateEntries(response)
    }

    function updateFeedEntry(response) {
        if (feedsPage) feedsPage.updateEntry(response)
    }

    function updateSyncStatus(status) {
        if (settingsPage) {
            settingsPage.updateSyncStatus(status)
        }
        if (bookmarksPage) {
            bookmarksPage.updateSyncStatus(status)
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
        onRequestSyncStatus: {
            syncStatusRequested()
        }
        onSyncNow: {
            syncNowRequested()
        }
        onTrustSyncServer: {
            contentArea.trustSyncServer()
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
        onEditBookmarkRequested: (bookmark) => {
            contentArea.editBookmarkRequested(bookmark)
        }
        onAddFolderRequested: {
            contentArea.addFolderRequested()
        }
        onOpenFeeds: {
            contentArea.openFeedsRequested()
        }
        onSyncNow: {
            contentArea.syncNowRequested()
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

    // Feeds page (shown when showFeedsPage is true)
    FeedsPage {
        id: feedsPage
        anchors.fill: parent
        visible: showFeedsPage
        scaleFactor: contentArea.scaleFactor
        globalPadding: contentArea.globalPadding
        globalTextSize: contentArea.globalTextSize

        onBackClicked: browserWindow.showFeedsPage = false
        onFeedsRequested: contentArea.feedsListRequested()
        onRefreshRequested: contentArea.feedsRefreshRequested()
        onEntriesRequested: (id) => contentArea.feedEntriesRequested(id)
        onEntryRequested: (feedId, url) => contentArea.feedEntryRequested(feedId, url)
        onEntryLinkActivated: (url) => {
            if (!browserWindow.shouldNavigate(url)) return
            contentArea.feedLinkRequested(url, feedsPage.selectedFeedId)
            browserWindow.showFeedsPage = false
        }
        onMarkReadRequested: (feedId, url) => contentArea.feedMarkReadRequested({"id": feedId, "url": url, "all": false})
        onMarkAllReadRequested: (feedId) => contentArea.feedMarkReadRequested({"id": feedId, "all": true})
    }

    // Main content area (shown when neither bookmarks nor settings page is visible).
    // ScreenModeItem (xochitl's own QML type) selects the e-ink waveform for
    // this area: Animation while scrolling for fast partial updates, Content
    // once it stops for a full-quality repaint that clears ghosting.
    ScreenModeItem {
        id: contentMode
        anchors.fill: parent
        anchors.leftMargin: globalPadding * scaleFactor
        anchors.rightMargin: globalPadding * scaleFactor
        anchors.topMargin: globalPadding
        anchors.bottomMargin: globalPadding
        visible: !showSettingsPage && !showBookmarksPage && !showFeedsPage
        mode: (mainContentFlick.moving || mainContentFlick.flicking)
              ? ScreenModeItem.Animation
              : ScreenModeItem.Content

        // Interactive finger scrolling; StopAtBounds removes the rubber-band
        // overscroll past the ends that reads badly on e-ink, and the flick is
        // kept short/gentle to limit repaint ghosting.
        Flickable {
            id: mainContentFlick
            anchors.fill: parent
            clip: true
            interactive: true
            flickableDirection: Flickable.VerticalFlick
            boundsBehavior: Flickable.StopAtBounds
            flickDeceleration: 2500
            maximumFlickVelocity: 2500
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
        visible: !showSettingsPage && !showBookmarksPage && !showFeedsPage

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
        visible: !showSettingsPage && !showBookmarksPage && !showFeedsPage

        TapHandler {
            onTapped: contentArea.scrollByPage(1)
        }
    }
}
