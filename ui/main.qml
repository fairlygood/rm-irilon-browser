import QtQuick 2.15
import QtQuick.Controls 2.15
import net.asivery.AppLoad 1.0

Rectangle {
    id: mainWindow
    width: Screen.width
    height: Screen.height
    color: "#ffffff"

    // Application state properties. History is owned here (single source of
    // truth); BrowserWindow only receives canGoBack/canGoForward.
    property string currentUrl: ""
    property real scaleFactor: 2.0
    property int globalTextSize: 18
    property int globalPadding: 60
    property string homepageUrl: ""
    property string proxyUrl: ""   // Proxy used to fetch http(s) URLs ("" = none)
    property int proxyPort: 0
    property bool isBookmarked: false
    property bool showSettingsPage: false
    property bool showBookmarksPage: false
    property bool showFeedsPage: false
    property var bookmarks: []
    property var history: []
    property int historyIndex: -1
    // When a page is opened from a feed entry, remember the history slot so
    // Back returns to the Feeds page instead of the previous browser page.
    property var feedReturn: null
    // URL of the page currently displayed (updated only when a page actually
    // loads); used to restore the URL bar after a failed navigation.
    property string lastShownUrl: ""
    // In-flight navigation descriptor: {kind, slot, fromIndex}. Kinds:
    //   "new"      a new entry was pushed at slot
    //   "traverse" back/forward to slot (fromIndex is where we came from)
    //   "refresh"  re-fetch of history slot (no index change)
    //   "restore"  session restore fetch of slot
    // The response is matched against this instead of guessing from URLs.
    property var pendingNav: null
    // URL waiting for the user to pick a certificate (CERTIFICATE_SELECT).
    property string pendingCertUrl: ""
    // True once the backend has answered SESSION_GET (success or empty).
    property bool sessionChecked: false
    // True once the backend has answered SETTINGS_GET at least once.
    property bool settingsLoaded: false
    property int startupAttempts: 0

    onCurrentUrlChanged: {
        // Update isBookmarked status based on current URL
        var bookmarked = false;
        if (bookmarks && bookmarks.length > 0) {
            for (var i = 0; i < bookmarks.length; i++) {
                if (bookmarks[i].url === currentUrl) {
                    bookmarked = true;
                    break;
                }
            }
        }
        isBookmarked = bookmarked;
    }

    onBookmarksChanged: {
        // Update isBookmarked status based on current URL
        var bookmarked = false;
        if (bookmarks && bookmarks.length > 0) {
            for (var i = 0; i < bookmarks.length; i++) {
                if (bookmarks[i].url === currentUrl) {
                    bookmarked = true;
                    break;
                }
            }
        }
        isBookmarked = bookmarked;
    }

    onShowSettingsPageChanged: {
        browserWindow.showSettingsPage = showSettingsPage
    }

    onShowBookmarksPageChanged: {
        browserWindow.showBookmarksPage = showBookmarksPage
    }

    onShowFeedsPageChanged: {
        browserWindow.showFeedsPage = showFeedsPage
    }

    signal close()

    function unloading() {
    }

    // Helper function to extract first heading from Gemini content
    function getFirstHeading(content) {
        if (!content) return "Untitled"
        var lines = content.split('\n')
        for (var i = 0; i < lines.length; i++) {
            var line = lines[i]
            if (line.startsWith('# ')) {
                return line.substring(2).trim()
            } else if (line.startsWith('## ')) {
                return line.substring(3).trim()
            } else if (line.startsWith('### ')) {
                return line.substring(4).trim()
            }
        }
        return "Untitled"
    }

    Component.onCompleted: {
        requestStartupState()
    }

    // The backend process and the frontend start in parallel, so the very
    // first request can be dropped before the backend is connected (or the
    // backend's connection event can arrive before the frontend is ready).
    // Retry a few times until both settings and session have been answered.
    function requestStartupState() {
        endpoint.sendMessage(701, "{}") // SETTINGS_GET
        endpoint.sendMessage(801, "{}") // SESSION_GET
        endpoint.sendMessage(901, "{}") // SYNC_STATUS_GET
    }

    Timer {
        id: startupRetryTimer
        interval: 500
        repeat: true
        running: !mainWindow.settingsLoaded || !mainWindow.sessionChecked
        onTriggered: {
            mainWindow.startupAttempts += 1
            if (mainWindow.startupAttempts > 20) {
                stop()
                return
            }
            if (!mainWindow.settingsLoaded) {
                endpoint.sendMessage(701, "{}") // SETTINGS_GET
            }
            if (!mainWindow.sessionChecked) {
                endpoint.sendMessage(801, "{}") // SESSION_GET
            }
        }
    }

    // Persist navigation state so the next launch can restore the last page.
    function saveSession() {
        endpoint.sendMessage(803, JSON.stringify({
            "history": history,
            "historyIndex": historyIndex,
            "lastShownUrl": lastShownUrl
        })) // SESSION_SAVE
    }

    // Load the homepage only when no session was restored and we are still on
    // the initial blank page.
    function maybeLoadHomepage() {
        if (!sessionChecked || currentUrl !== "" || !homepageUrl) return
        navigate(homepageUrl, "new")
    }

    // The single entry point for every navigation. kind is one of:
    // "new" (link/typed/home/bookmark/search result), "back", "forward",
    // "refresh". History is mutated here and the resulting entry is tied to
    // pendingNav, so the backend response settles exactly that entry.
    function navigate(url, kind) {
        if (kind === "back") {
            if (historyIndex <= 0) return
            var backIndex = historyIndex - 1
            pendingNav = {"kind": "traverse", "slot": backIndex, "fromIndex": historyIndex}
            historyIndex = backIndex
            currentUrl = history[backIndex]
            endpoint.sendMessage(2, currentUrl) // GEMINI_REQUEST_CACHED
            return
        }
        if (kind === "forward") {
            if (historyIndex >= history.length - 1) return
            var fwdIndex = historyIndex + 1
            pendingNav = {"kind": "traverse", "slot": fwdIndex, "fromIndex": historyIndex}
            historyIndex = fwdIndex
            currentUrl = history[fwdIndex]
            endpoint.sendMessage(2, currentUrl) // GEMINI_REQUEST_CACHED
            return
        }
        if (!url) return
        if (kind === "refresh") {
            pendingNav = {"kind": "refresh", "slot": historyIndex}
            currentUrl = url
            endpoint.sendMessage(1, url) // GEMINI_REQUEST
            return
        }
        // "new" navigation. Re-opening the page already at the current slot is
        // a refresh, not a duplicate entry.
        if (historyIndex >= 0 && historyIndex < history.length && history[historyIndex] === url) {
            pendingNav = {"kind": "refresh", "slot": historyIndex}
            currentUrl = url
            endpoint.sendMessage(1, url) // GEMINI_REQUEST
            return
        }
        if (historyIndex < history.length - 1 && historyIndex >= 0) {
            history = history.slice(0, historyIndex + 1)
        }
        history.push(url)
        historyIndex = history.length - 1
        pendingNav = {"kind": "new", "slot": historyIndex}
        currentUrl = url
        endpoint.sendMessage(1, url) // GEMINI_REQUEST
    }

    // Navigate to a link opened from the Feeds page (entry content or a
    // non-Gemini entry). Back from this page returns to the Feeds page.
    function navigateFromFeed(url, feedId) {
        if (!url) return
        navigate(url, "new")
        feedReturn = {"slot": historyIndex, "feedId": feedId}
    }

    // Browser Back: if the current slot was opened from a feed entry, reveal
    // the Feeds page again; otherwise walk browser history.
    function goBack() {
        if (feedReturn && historyIndex >= 0 && historyIndex === feedReturn.slot &&
            historyIndex < history.length) {
            feedReturn = null
            showFeedsPage = true
            browserWindow.showFeedsPage = true
            return
        }
        navigate("", "back")
    }

    // Settle a failed or interrupted navigation: restore the URL bar and
    // history position to the last successfully displayed page.
    function rollbackNavigation() {
        var nav = pendingNav
        pendingNav = null
        if (!nav) {
            currentUrl = lastShownUrl
            saveSession()
            return
        }
        if (nav.kind === "new") {
            // The entry pushed by this navigation is the last one: drop it.
            if (historyIndex === history.length - 1 && historyIndex === nav.slot) {
                history.pop()
            }
            if (feedReturn && feedReturn.slot === nav.slot) {
                feedReturn = null
            }
            historyIndex = history.length > 0 ? history.length - 1 : -1
        } else if (nav.kind === "traverse") {
            historyIndex = nav.fromIndex
        }
        currentUrl = lastShownUrl
        saveSession()
    }

    function failNavigation(message) {
        errorDialog.errorMessage = message || "Unknown error"
        errorDialog.visible = true
        rollbackNavigation()
    }

    // Settle a successful navigation: redirects can change the requested URL,
    // so the tied entry is updated to the final URL before displaying.
    function finishNavigation(finalUrl) {
        var nav = pendingNav
        pendingNav = null
        var maxEntries = 200
        if (nav && (nav.kind === "new" || nav.kind === "traverse" ||
                    nav.kind === "refresh" || nav.kind === "restore")) {
            if (nav.slot >= 0 && nav.slot < history.length) {
                history[nav.slot] = finalUrl
                historyIndex = nav.slot
            }
        } else if (finalUrl && (historyIndex < 0 || historyIndex >= history.length ||
                                history[historyIndex] !== finalUrl)) {
            // Response with no tracked request (e.g. a search input result):
            // record it as a new entry.
            if (historyIndex < history.length - 1 && historyIndex >= 0) {
                history = history.slice(0, historyIndex + 1)
            }
            history.push(finalUrl)
            historyIndex = history.length - 1
        }
        if (history.length > maxEntries) {
            var drop = history.length - maxEntries
            history = history.slice(drop)
            historyIndex = Math.max(-1, historyIndex - drop)
            if (feedReturn) {
                if (feedReturn.slot >= drop) {
                    feedReturn.slot -= drop
                } else {
                    feedReturn = null
                }
            }
        }
        currentUrl = finalUrl
        lastShownUrl = finalUrl
        browserWindow.lastClickedElement = null
        saveSession()
    }

    // Page info for the current page: URL, host, pinned fingerprint, bypass.
    function openPageInfo() {
        var url = currentUrl || lastShownUrl || ""
        pageInfoDialog.pageUrl = url
        pageInfoDialog.host = ""
        pageInfoDialog.fingerprint = ""
        pageInfoDialog.bypassed = false
        pageInfoDialog.clientFingerprint = ""
        pageInfoDialog.clientSubject = ""
        pageInfoDialog.subscribed = false
        pageInfoDialog.feedType = ""
        pageInfoDialog.visible = true
        endpoint.sendMessage(619, JSON.stringify({"url": url})) // PAGE_INFO_GET
    }

    function refreshPageInfo() {
        if (!pageInfoDialog.visible) return
        endpoint.sendMessage(619, JSON.stringify({"url": pageInfoDialog.pageUrl})) // PAGE_INFO_GET
    }

    AppLoad {
        id: endpoint
        applicationID: "gemini-browser"

        onMessageReceived: (type, contents) => {
            try {
                if (type === 151) {  // INLINE_IMAGE_RESPONSE
                    // Handle inline image response - insert image at link position
                    var response = JSON.parse(contents)
                    if (response.success && response.isInline && response.imagePath) {
                        if (browserWindow.lastClickedElement) {
                            // The image was requested by tapping a link: preview it
                            // inline, directly beneath that link.
                            var inlineContent = "inline/" + (response.mimeType || "unknown") + "\n" + response.imagePath;
                            browserWindow.appendInlineImage(inlineContent, browserWindow.lastClickedElement, response.url)
                            // Clear the stored element
                            browserWindow.lastClickedElement = null
                        } else {
                            // No link was clicked, so the image itself is the page
                            // (typed URL, bookmark or redirect). Show it standalone.
                            finishNavigation(response.url)
                            var imageContent = "image/" + (response.mimeType || "unknown") + "\n" + response.imagePath;
                            browserWindow.updateContent(imageContent)
                        }
                    }
                } else if (type === 101) {  // GEMINI_RESPONSE
                    var response = JSON.parse(contents)
                    if (response.success) {
                        finishNavigation(response.url)
                        // Image responses arrive separately as type 151
                        browserWindow.updateContent(response.content || "No content available", response.plainText === true)
                    } else {
                        failNavigation(response.error)
                    }
                } else if (type === 301) {  // BOOKMARK_RESPONSE
                    var response = JSON.parse(contents)
                    if (response.bookmarks !== undefined && response.bookmarks !== null) {
                        // Update from the backend even on failure: the bookmark
                        // icon is derived from this list, so an optimistic
                        // toggle that failed must be reverted.
                        bookmarks = response.bookmarks
                        // Update the BookmarksPage if it's visible
                        browserWindow.updateBookmarksPage(response.bookmarks)
                    } else if (!response.success) {
                        // Some error paths carry no list; ask for the current one.
                        endpoint.sendMessage(203, "{}") // BOOKMARK_LIST
                    }
                } else if (type === 703) {  // SETTINGS_RESPONSE
                    try {
                        var response = JSON.parse(contents)
                        if (response.success && response.settings !== undefined) {
                            settingsLoaded = true
                            // Update settings in main
                            homepageUrl = response.settings.homepage || ""
                            globalTextSize = response.settings.textSize
                            globalPadding = response.settings.padding
                            // Ignore scaleFactor as it's a frontend-only property
                            // Update settings in BrowserWindow
                            browserWindow.homepageUrl = homepageUrl
                            browserWindow.globalTextSize = globalTextSize
                            browserWindow.globalPadding = globalPadding
                            // Keep a copy of proxy settings for http(s) gating
                            proxyUrl = response.settings.proxyUrl || ""
                            proxyPort = response.settings.proxyPort || 0
                            // Update settings in SettingsPage via ContentArea
                            browserWindow.updateSettingsPage(response.settings)
                                                        // Load the homepage only once both settings and the
                            // saved session have answered (see maybeLoadHomepage).
                            maybeLoadHomepage()
                            refreshPageInfo()
                        }
                    } catch (e) {
                        console.warn("irilon: message handler error: " + e)
                    }
                } else if (type === 401) {  // INPUT_REQUEST
                    var request = JSON.parse(contents)
                    // The navigation stops at the input prompt; restore the
                    // previous page until the user answers (the re-issued
                    // request will arrive as a fresh response).
                    rollbackNavigation()
                    inputDialog.inputUrl = request.url || ""
                    inputDialog.inputPrompt = request.prompt || "Enter input:"
                    inputDialog.isSensitive = request.sensitive || false
                    inputDialog.visible = true
                } else if (type === 605) {  // CERTIFICATE_RESPONSE
                    var response = JSON.parse(contents)
                    if (response.success) {
                        // Handle both undefined (not returned) and empty array cases
                        var certs = response.certificates
                        if (certs === undefined) {
                            certs = []
                        }
                        browserWindow.updateCertificates(certs)
                    }
                } else if (type === 606) {  // CERTIFICATE_SELECT
                    var request = JSON.parse(contents)
                    pendingCertUrl = request.url || ""
                    rollbackNavigation()
                    certificateSelectDialog.certSelectUrl = request.url || ""
                    certificateSelectDialog.certificates = request.certificates || []
                    certificateSelectDialog.visible = true
                } else if (type === 614) {  // CERTIFICATE_ASSOCIATIONS (no page reload)
                    var response = JSON.parse(contents)
                    if (response.success) {
                        var assocs = response.associations
                        if (assocs === undefined) {
                            assocs = {}
                        }
                        browserWindow.updateCertificateAssociations(assocs)
                    }
                } else if (type === 607) {  // CERTIFICATE_ASSOCIATION_UPDATE
                    var response = JSON.parse(contents)
                    if (response.success) {
                        var assocs = response.associations
                        if (assocs === undefined) {
                            assocs = {}
                        }
                        browserWindow.updateCertificateAssociations(assocs)
                    }
                    // Reload the page that needed the certificate (or the
                    // current page after a disassociation) as a fresh
                    // navigation so history settles normally.
                    var reloadUrl = pendingCertUrl || currentUrl
                    pendingCertUrl = ""
                    if (reloadUrl) {
                        navigate(reloadUrl, "new")
                    }
                } else if (type === 612) {  // CERTIFICATE_CHANGED
                    var response = JSON.parse(contents)
                    rollbackNavigation()
                    certificateChangedDialog.changedUrl = (response && response.url) || ""
                    certificateChangedDialog.host = (response && response.host) || ""
                    certificateChangedDialog.oldFingerprint = (response && response.oldFingerprint) || ""
                    certificateChangedDialog.newFingerprint = (response && response.newFingerprint) || ""
                    certificateChangedDialog.visible = true
                } else if (type === 802) {  // SESSION_RESPONSE
                    var session = JSON.parse(contents)
                    sessionChecked = true
                    if (session && session.history && session.history.length > 0 && session.lastShownUrl) {
                        history = session.history
                        var restoredIndex = session.historyIndex
                        if (restoredIndex < 0 || restoredIndex >= history.length) {
                            restoredIndex = history.length - 1
                        }
                        historyIndex = restoredIndex
                        lastShownUrl = session.lastShownUrl
                        currentUrl = session.lastShownUrl
                        pendingNav = {"kind": "restore", "slot": historyIndex}
                        // Cached-first: show the restored page instantly (and offline)
                        endpoint.sendMessage(2, session.lastShownUrl) // GEMINI_REQUEST_CACHED
                    } else {
                        maybeLoadHomepage()
                    }
                } else if (type === 616) {  // KNOWN_HOSTS_RESPONSE
                    // Reply to a forget request; refresh the open page info dialog
                    refreshPageInfo()
                } else if (type === 620) {  // PAGE_INFO_RESPONSE
                    var info = JSON.parse(contents)
                    if (info && info.success) {
                        pageInfoDialog.pageUrl = info.url || pageInfoDialog.pageUrl
                        pageInfoDialog.host = info.host || ""
                        pageInfoDialog.fingerprint = info.fingerprint || ""
                        pageInfoDialog.bypassed = info.bypassed === true
                        pageInfoDialog.clientFingerprint = info.clientFingerprint || ""
                        pageInfoDialog.clientSubject = info.clientSubject || ""
                        pageInfoDialog.subscribed = info.subscribed === true
                        pageInfoDialog.feedType = info.feedType || ""
                    }
                } else if (type === 912) {  // FEEDS_RESPONSE
                    var feedsResp = JSON.parse(contents)
                    browserWindow.updateFeeds(feedsResp)
                } else if (type === 914) {  // FEED_ENTRIES_RESPONSE
                    var entriesResp = JSON.parse(contents)
                    browserWindow.updateFeedEntries(entriesResp)
                } else if (type === 918) {  // FEED_ENTRY_RESPONSE
                    var entryResp = JSON.parse(contents)
                    browserWindow.updateFeedEntry(entryResp)
                } else if (type === 610) {  // CERTIFICATE_EXPIRED
                    var response = JSON.parse(contents)
                    var expiredPage = (response && response.url) || lastShownUrl || ""
                    rollbackNavigation()
                    certificateExpiredDialog.expiredUrl = expiredPage
                    certificateExpiredDialog.visible = true
                } else if (type === 902) {  // SYNC_STATUS_RESPONSE
                    var status = JSON.parse(contents)
                    if (status) browserWindow.updateSyncStatus(status)
                } else if (type === 904) {  // SYNC_RESPONSE
                    var syncResult = JSON.parse(contents)
                    if (syncResult && syncResult.status)
                        browserWindow.updateSyncStatus(syncResult.status)
                }
            } catch (e) {
                console.warn("irilon: message handler error: " + e)
            }
        }
    }

    BrowserWindow {
        id: browserWindow
        anchors.fill: parent
        currentUrl: parent.currentUrl
        scaleFactor: parent.scaleFactor
        globalTextSize: parent.globalTextSize
        globalPadding: parent.globalPadding
        homepageUrl: parent.homepageUrl
        proxyUrl: parent.proxyUrl
        proxyPort: parent.proxyPort
        isBookmarked: parent.isBookmarked
        bookmarks: parent.bookmarks
        showSettingsPage: false
        canGoBack: mainWindow.historyIndex > 0 || (mainWindow.feedReturn !== null && mainWindow.historyIndex === mainWindow.feedReturn.slot)
        canGoForward: mainWindow.historyIndex < mainWindow.history.length - 1

        onSyncStatusRequested: {
            endpoint.sendMessage(901, "{}") // SYNC_STATUS_GET
        }
        onSyncNowRequested: {
            endpoint.sendMessage(903, "{}") // SYNC_NOW
        }
        onTrustSyncServer: {
            endpoint.sendMessage(905, "{}") // SYNC_TRUST_SERVER
        }
        onEditBookmarkRequested: (bookmark) => {
            bookmarkEditDialog.openFor(bookmark, mainWindow.bookmarks)
        }
        onAddFolderRequested: {
            addFolderDialog.openFor(mainWindow.bookmarks)
        }
        onOpenFeedsRequested: {
            mainWindow.showBookmarksPage = false
            browserWindow.showBookmarksPage = false
            mainWindow.showFeedsPage = true
            browserWindow.showFeedsPage = true
            endpoint.sendMessage(911, "{}") // FEEDS_GET
            endpoint.sendMessage(915, "{}") // FEEDS_REFRESH
        }
        onFeedsListRequested: {
            endpoint.sendMessage(911, "{}") // FEEDS_GET
        }
        onFeedsRefreshRequested: {
            endpoint.sendMessage(915, "{}") // FEEDS_REFRESH
        }
        onFeedEntriesRequested: (feedId) => {
            endpoint.sendMessage(913, JSON.stringify({"id": feedId})) // FEED_ENTRIES_GET
        }
        onFeedEntryRequested: (feedId, url) => {
            endpoint.sendMessage(917, JSON.stringify({"id": feedId, "url": url})) // FEED_ENTRY_GET
        }
        onFeedLinkRequested: (url, feedId) => {
            mainWindow.navigateFromFeed(url, feedId)
        }
        onFeedMarkReadRequested: (payload) => {
            endpoint.sendMessage(916, JSON.stringify(payload)) // FEED_MARK_READ
        }

        Component.onCompleted: {
        }

        // Helper function to check if URL is an image resource
        function isImageUrl(url) {
            if (!url) return false;
            var lowerUrl = url.toLowerCase();
            var imageExtensions = ['.png', '.jpg', '.jpeg', '.gif', '.webp', '.svg', '.bmp', '.ico'];
            for (var i = 0; i < imageExtensions.length; i++) {
                if (lowerUrl.endsWith(imageExtensions[i])) {
                    return true;
                }
            }
            return false;
        }

        onUrlChanged: (url) => {
            mainWindow.navigate(url, "new")
        }

        onNavigateBack: {
            mainWindow.goBack()
        }

        onNavigateForward: {
            mainWindow.navigate("", "forward")
        }

        onNavigateHome: {
            // Handle home navigation
            if (homepageUrl) {
                // An http(s) homepage still needs a configured proxy
                if (!browserWindow.shouldNavigate(homepageUrl)) return
                mainWindow.navigate(homepageUrl, "new")
            } else {
                // Show homepage not set dialog
                homepageNotSetDialog.visible = true
            }
        }

        onShowSettings: {
            // Handle show settings
            showSettingsPage = true
            browserWindow.showSettingsPage = true
            // Request settings from backend
            endpoint.sendMessage(701, "{}") // SETTINGS_GET
        }

        onShowBookmarks: {
            // Handle show bookmarks
            showBookmarksPage = true
            browserWindow.showBookmarksPage = true
            // Request bookmark list from backend
            endpoint.sendMessage(203, "{}") // BOOKMARK_LIST
        }

        onSaveSettingsRequested: (settings) => {
            // Send settings to backend
            endpoint.sendMessage(702, JSON.stringify(settings)) // SETTINGS_SAVE
        }


        onToggleBookmark: {
            // Handle toggle bookmark
            if (currentUrl) {
                if (isBookmarked) {
                    // Remove bookmark
                    isBookmarked = false
                    endpoint.sendMessage(202, currentUrl) // BOOKMARK_REMOVE
                } else {
                    // Add bookmark
                    var title = getFirstHeading(browserWindow.currentPageContent)
                    var bookmarkData = {
                        "url": currentUrl,
                        "title": title
                    }
                    isBookmarked = true
                    endpoint.sendMessage(201, JSON.stringify(bookmarkData)) // BOOKMARK_ADD
                }
            }
        }

        onDeleteBookmarkRequested: (url) => {
            // Send message to backend to delete the bookmark
            endpoint.sendMessage(202, url) // BOOKMARK_REMOVE
        }

        onRefreshPage: {
            if (currentUrl) {
                mainWindow.navigate(currentUrl, "refresh")
            }
        }

        onGenerateCertificateRequested: (commonName) => {
            var request = {
                "commonName": commonName
            }
            endpoint.sendMessage(604, JSON.stringify(request)) // CERTIFICATE_GENERATE
        }

        onDeleteCertificateRequested: (fingerprint) => {
            endpoint.sendMessage(603, fingerprint) // CERTIFICATE_REMOVE
            // Backend will send updated certificate list (605) and associations (607)
        }

        onDeleteAssociationRequested: (domain) => {
            endpoint.sendMessage(609, domain) // CERTIFICATE_DISASSOCIATE
            // Backend will send updated associations list (607)
        }

        onListCertificatesRequested: {
            endpoint.sendMessage(601, "{}") // CERTIFICATE_LIST
        }

        onListAssociationsRequested: {
            endpoint.sendMessage(608, "{}") // CERTIFICATE_LIST_ASSOCIATIONS
        }

        onHttpLinkBlocked: (url) => {
            // Explain that http(s) needs a configured proxy instead of navigating
            httpLinkDialog.visible = true
        }

        onPageInfoRequested: {
            mainWindow.openPageInfo()
        }
    }

    // Certificate selection dialog
    CertificateSelectDialog {
        id: certificateSelectDialog
        scaleFactor: parent.scaleFactor

        onCertificateSelected: (url, certificateId) => {
            certificateSelectDialog.visible = false
            var response = {
                "url": url,
                "certificateId": certificateId
            }
            endpoint.sendMessage(607, JSON.stringify(response)) // CERTIFICATE_SELECT_RESPONSE
        }

        onCertificateCancelled: (url) => {
            certificateSelectDialog.visible = false
            pendingCertUrl = ""
        }
    }

    // Input dialog
    InputDialog {
        id: inputDialog
        scaleFactor: parent.scaleFactor

        onInputSubmitted: (url, input) => {
            inputDialog.visible = false
            var response = {
                "url": url,
                "input": input
            }
            endpoint.sendMessage(402, JSON.stringify(response)) // INPUT_RESPONSE
        }

        onInputCancelled: (url) => {
            inputDialog.visible = false
            endpoint.sendMessage(403, url) // INPUT_CANCEL
        }
    }

    // HTTP Link dialog
    HttpLinkDialog {
        id: httpLinkDialog
        scaleFactor: parent.scaleFactor
        visible: false
    }

    // Certificate expired dialog
    CertificateExpiredDialog {
        id: certificateExpiredDialog
        scaleFactor: parent.scaleFactor
        visible: false

        onCertificateBypassed: (url) => {
            certificateExpiredDialog.visible = false
            // Tell the backend to bypass certificate validation for this host
            endpoint.sendMessage(611, url) // CERTIFICATE_BYPASS
            // Re-request the page so it loads with the bypassed certificate
            if (url) {
                mainWindow.navigate(url, "new")
            }
        }
    }

    // Homepage not set dialog
    HomepageNotSetDialog {
        id: homepageNotSetDialog
        scaleFactor: parent.scaleFactor
        visible: false
    }

    // Certificate changed (TOFU mismatch) dialog
    CertificateChangedDialog {
        id: certificateChangedDialog
        scaleFactor: parent.scaleFactor
        visible: false

        onTrustNew: (url, fingerprint) => {
            certificateChangedDialog.visible = false
            // Record the new fingerprint for the host, then load the page
            endpoint.sendMessage(613, JSON.stringify({"url": url, "fingerprint": fingerprint})) // CERTIFICATE_TRUST_NEW
            if (url) {
                mainWindow.navigate(url, "new")
            }
        }
    }

    // Bookmark edit dialog (title, folder move, delete)
    BookmarkEditDialog {
        id: bookmarkEditDialog
        scaleFactor: parent.scaleFactor
        visible: false

        onSaveRequested: (payload) => {
            endpoint.sendMessage(204, JSON.stringify(payload)) // BOOKMARK_UPDATE
        }
        onDeleteRequested: (payload) => {
            endpoint.sendMessage(202, JSON.stringify(payload)) // BOOKMARK_REMOVE by id
        }
    }

    // New folder dialog
    AddFolderDialog {
        id: addFolderDialog
        scaleFactor: parent.scaleFactor
        visible: false

        onCreateRequested: (payload) => {
            endpoint.sendMessage(205, JSON.stringify(payload)) // BOOKMARK_ADD_FOLDER
        }
    }

    // Page info dialog (current URL, pinned certificate fingerprint, bypass)
    PageInfoDialog {
        id: pageInfoDialog
        scaleFactor: parent.scaleFactor
        visible: false

        onForgetCertificate: (host) => {
            endpoint.sendMessage(617, host) // KNOWN_HOST_FORGET
        }
        onRemoveBypass: (host) => {
            endpoint.sendMessage(618, host) // BYPASS_REMOVE
        }
        onSubscribeRequested: {
            pageInfoDialog.visible = false
            subscribeDialog.openFor(pageInfoDialog.pageUrl, pageInfoDialog.feedType)
        }
        onUnsubscribeRequested: {
            pageInfoDialog.visible = false
            endpoint.sendMessage(207, JSON.stringify({"url": pageInfoDialog.pageUrl})) // BOOKMARK_UNSUBSCRIBE
        }
    }

    // Subscribe to feed dialog
    SubscribeDialog {
        id: subscribeDialog
        scaleFactor: parent.scaleFactor
        visible: false

        onSubscribeRequested: (payload) => {
            endpoint.sendMessage(206, JSON.stringify(payload)) // BOOKMARK_SUBSCRIBE
        }
    }

    // Error dialog
    ErrorDialog {
        id: errorDialog
        scaleFactor: parent.scaleFactor
        visible: false
    }
}