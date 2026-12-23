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
    property var bookmarks: []
    property var history: []
    property int historyIndex: -1
    // URL of the page currently displayed (updated only when a page actually
    // loads); used to restore the URL bar after a failed navigation.
    property string lastShownUrl: ""
    // Set when a brand-new URL is optimistically appended to history, so a
    // failed fetch for it can be rolled back again.
    property string pendingNewEntry: ""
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
        currentUrl = homepageUrl
        pendingNewEntry = ""
        endpoint.sendMessage(1, homepageUrl) // GEMINI_REQUEST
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
                            pendingNewEntry = ""
                            lastShownUrl = response.url
                            currentUrl = response.url
                            var imageContent = "image/" + (response.mimeType || "unknown") + "\n" + response.imagePath;
                            browserWindow.updateContent(imageContent)
                        }
                    }
                } else if (type === 101) {  // GEMINI_RESPONSE
                    var response = JSON.parse(contents)
                    if (response.success) {
                        currentUrl = response.url

                        // Resolve the optimistic history entry made when the
                        // navigation started. On a redirect response.url differs
                        // from the requested URL, so replace the entry rather
                        // than adding a second one.
                        if (pendingNewEntry !== "") {
                            if (history.length > 0 && history[history.length - 1] === pendingNewEntry) {
                                history[history.length - 1] = response.url
                                historyIndex = history.length - 1
                            }
                            pendingNewEntry = ""
                        } else if (historyIndex < 0 || historyIndex >= history.length ||
                                   history[historyIndex] !== response.url) {
                            // A navigation that did not go through onUrlChanged
                            // (e.g. the homepage loaded at startup).
                            if (history.length === 0 || history[history.length - 1] !== response.url) {
                                if (historyIndex < history.length - 1 && historyIndex >= 0) {
                                    history = history.slice(0, historyIndex + 1)
                                }
                                history.push(response.url)
                                historyIndex = history.length - 1
                            }
                        }

                        // Update content in ContentArea through BrowserWindow
                        // (note: image responses arrive separately as type 151)
                        browserWindow.updateContent(response.content || "No content available", response.plainText === true)
                        lastShownUrl = response.url
                        // No click context carries over into a freshly loaded page
                        browserWindow.lastClickedElement = null
                        saveSession()
                    } else {
                        // Show error dialog with the error message
                        errorDialog.errorMessage = response.error || "Unknown error"
                        errorDialog.visible = true

                        // A failed page navigation must not leave the URL bar on a
                        // page that isn't shown. Restore the last successfully
                        // displayed page and repair the history state.
                        if (response.url && response.url === currentUrl) {
                            // Drop the optimistic entry appended for this attempt
                            if (pendingNewEntry === response.url) {
                                pendingNewEntry = ""
                                if (history.length > 0 &&
                                    history[history.length - 1] === response.url) {
                                    history.pop()
                                }
                            }
                            currentUrl = lastShownUrl
                            if (history.length === 0) {
                                historyIndex = -1
                            } else {
                                var shownIndex = history.indexOf(lastShownUrl)
                                if (shownIndex >= 0) {
                                    historyIndex = shownIndex
                                }
                            }
                            saveSession()
                        }
                    }
                } else if (type === 301) {  // BOOKMARK_RESPONSE
                    var response = JSON.parse(contents)
                    if (response.success && response.bookmarks !== undefined) {
                        bookmarks = response.bookmarks
                        // Update the BookmarksPage if it's visible
                        browserWindow.updateBookmarksPage(response.bookmarks)
                    }
                } else if (type === 703) {  // SETTINGS_RESPONSE
                    try {
                        var response = JSON.parse(contents)
                        if (response.success && response.settings !== undefined) {
                            settingsLoaded = true
                            // Update settings in main
                            homepageUrl = response.settings.homepage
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
                        }
                    } catch (e) {
                        console.warn("irilon: message handler error: " + e)
                    }
                } else if (type === 401) {  // INPUT_REQUEST
                    var request = JSON.parse(contents)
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
                    // Automatically reload the current page to use the newly associated certificate
                    if (currentUrl && currentUrl !== "") {
                        endpoint.sendMessage(1, currentUrl) // GEMINI_REQUEST
                    }
                } else if (type === 612) {  // CERTIFICATE_CHANGED
                    var response = JSON.parse(contents)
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
                        pendingNewEntry = ""
                        // Cached-first: show the restored page instantly (and offline)
                        endpoint.sendMessage(2, session.lastShownUrl) // GEMINI_REQUEST_CACHED
                    } else {
                        maybeLoadHomepage()
                    }
                } else if (type === 616) {  // KNOWN_HOSTS_RESPONSE
                    var known = JSON.parse(contents)
                    browserWindow.updateKnownHosts((known && known.hosts) || {})
                } else if (type === 610) {  // CERTIFICATE_EXPIRED
                    var response = JSON.parse(contents)
                    certificateExpiredDialog.expiredUrl = (response && response.url) || currentUrl || ""
                    certificateExpiredDialog.visible = true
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
        canGoBack: mainWindow.historyIndex > 0
        canGoForward: mainWindow.historyIndex < mainWindow.history.length - 1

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
            // Single owner of navigation state: mainWindow displays the target
            // immediately (optimistically) and records one history entry; the
            // GEMINI_RESPONSE handler then finalises it (e.g. redirect target).
            mainWindow.currentUrl = url
            // Skip history for image URLs - they're not pages
            var isImage = browserWindow.isImageUrl(url);
            if (isImage) {
                mainWindow.pendingNewEntry = "";
            } else {
                var isNavigation = false;
                var navigationIndex = -1;
                for (var i = 0; i < mainWindow.history.length; i++) {
                    if (mainWindow.history[i] === url) {
                        isNavigation = true;
                        navigationIndex = i;
                        break;
                    }
                }

                if (isNavigation) {
                    // Update historyIndex to point to the navigated URL
                    mainWindow.historyIndex = navigationIndex;
                    mainWindow.pendingNewEntry = "";
                } else if (mainWindow.history.length === 0 || mainWindow.history[mainWindow.history.length - 1] !== url) {
                    // Remove forward history if we're navigating to a new URL
                    if (mainWindow.historyIndex < mainWindow.history.length - 1 && mainWindow.historyIndex >= 0) {
                        mainWindow.history = mainWindow.history.slice(0, mainWindow.historyIndex + 1)
                    }
                    mainWindow.history.push(url)
                    mainWindow.historyIndex = mainWindow.history.length - 1
                    // Remember the optimistic entry so a failed fetch can roll it back
                    mainWindow.pendingNewEntry = url
                } else {
                    mainWindow.pendingNewEntry = "";
                }
            }
            // Send message to backend to fetch the page
            endpoint.sendMessage(1, url) // GEMINI_REQUEST
        }

        onNavigateBack: {
            // Handle back navigation
            if (mainWindow.historyIndex > 0) {
                mainWindow.historyIndex--;
                mainWindow.pendingNewEntry = "";
                var previousUrl = mainWindow.history[mainWindow.historyIndex];
                mainWindow.currentUrl = previousUrl;
                // Cached-first: back/forward should not re-fetch when cached
                endpoint.sendMessage(2, previousUrl) // GEMINI_REQUEST_CACHED
            }
        }

        onNavigateForward: {
            // Handle forward navigation
            if (mainWindow.historyIndex < mainWindow.history.length - 1) {
                mainWindow.historyIndex++;
                mainWindow.pendingNewEntry = "";
                var nextUrl = mainWindow.history[mainWindow.historyIndex];
                mainWindow.currentUrl = nextUrl;
                // Cached-first: back/forward should not re-fetch when cached
                endpoint.sendMessage(2, nextUrl) // GEMINI_REQUEST_CACHED
            }
        }

        onNavigateHome: {
            // Handle home navigation
            if (homepageUrl) {
                // An http(s) homepage still needs a configured proxy
                if (!browserWindow.shouldNavigate(homepageUrl)) return
                mainWindow.pendingNewEntry = "";
                mainWindow.currentUrl = homepageUrl;
                // Send message to backend to fetch the homepage
                endpoint.sendMessage(1, homepageUrl) // GEMINI_REQUEST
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

        onKnownHostsListRequested: {
            endpoint.sendMessage(615, "{}") // KNOWN_HOSTS_LIST
        }

        onForgetKnownHostRequested: (host) => {
            endpoint.sendMessage(617, host) // KNOWN_HOST_FORGET
        }

        onUnbypassHostRequested: (host) => {
            endpoint.sendMessage(618, host) // BYPASS_REMOVE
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
            // Handle refresh page
            if (currentUrl) {
                // Send message to backend to fetch the current page again
                endpoint.sendMessage(1, currentUrl) // GEMINI_REQUEST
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
            endpoint.sendMessage(1, url)   // GEMINI_REQUEST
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
            // Record the new fingerprint for the host, then reload the page
            endpoint.sendMessage(613, JSON.stringify({"url": url, "fingerprint": fingerprint})) // CERTIFICATE_TRUST_NEW
            endpoint.sendMessage(1, url) // GEMINI_REQUEST
        }
    }

    // Error dialog
    ErrorDialog {
        id: errorDialog
        scaleFactor: parent.scaleFactor
        visible: false
    }
}