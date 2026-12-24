import QtQuick 2.15
import QtQuick.Controls 2.15
import QtQuick.Layouts 1.15

Rectangle {
    id: pageInfoDialog
    width: parent.width
    height: parent.height
    color: "transparent"
    visible: false
    z: 100

    // Properties
    property string pageUrl: ""
    property string host: ""
    property string fingerprint: ""
    property bool bypassed: false
    property string clientFingerprint: ""
    property string clientSubject: ""
    property bool subscribed: false
    property string feedType: ""
    property real scaleFactor: 2

    // Signals
    signal close()
    signal forgetCertificate(string host)
    signal removeBypass(string host)
    signal subscribeRequested()
    signal unsubscribeRequested()

    function feedTypeLabel() {
        if (feedType === "headings") return "Headings feed"
        if (feedType === "tinylog") return "Tinylog feed"
        if (feedType === "autodetect") return "Auto-detect feed"
        return "Gemini feed"
    }

    function unloading() {
    }

    // Modal dialog centered (no dimming backdrop: on e-ink a translucent
    // overlay dithers and ghosts)
    Rectangle {
        id: dialogRect
        z: 1
        width: Math.min(parent.width * 0.9, 500 * scaleFactor)
        height: dialogLayout.implicitHeight + Math.round(40 * scaleFactor)
        x: (parent.width - width) / 2
        y: (parent.height - height) / 2
        color: "#ffffff"
        border.color: "#000000"
        border.width: 2
        radius: 8 * scaleFactor

        ColumnLayout {
            id: dialogLayout
            anchors.left: parent.left
            anchors.right: parent.right
            anchors.top: parent.top
            anchors.leftMargin: Math.round(20 * scaleFactor)
            anchors.rightMargin: Math.round(20 * scaleFactor)
            anchors.topMargin: Math.round(20 * scaleFactor)
            spacing: Math.round(12 * scaleFactor)

            Text {
                Layout.fillWidth: true
                text: "Page info"
                font.family: "Maple Mono"
                font.pixelSize: Math.round(16 * scaleFactor)
                font.bold: true
                color: "#000000"
            }

            Text {
                Layout.fillWidth: true
                text: pageInfoDialog.pageUrl || "(no page)"
                font.family: "Maple Mono"
                font.pixelSize: Math.round(13 * scaleFactor)
                color: "#000000"
                wrapMode: Text.WrapAnywhere
            }

            Text {
                Layout.fillWidth: true
                visible: pageInfoDialog.host !== ""
                text: "Host: " + pageInfoDialog.host
                font.family: "Maple Mono"
                font.pixelSize: Math.round(13 * scaleFactor)
                color: "#444444"
                wrapMode: Text.WrapAnywhere
            }

            Text {
                Layout.fillWidth: true
                text: "Certificate fingerprint:"
                font.family: "Maple Mono"
                font.pixelSize: Math.round(12 * scaleFactor)
                color: "#444444"
            }

            Text {
                Layout.fillWidth: true
                text: pageInfoDialog.fingerprint !== ""
                      ? pageInfoDialog.fingerprint
                      : "Not pinned for this host."
                font.family: "Maple Mono"
                font.pixelSize: Math.round(11 * scaleFactor)
                color: "#000000"
                wrapMode: Text.WrapAnywhere
            }

            Text {
                Layout.fillWidth: true
                visible: pageInfoDialog.bypassed
                text: "Certificate validation is bypassed for this host."
                font.family: "Maple Mono"
                font.pixelSize: Math.round(12 * scaleFactor)
                color: "#000000"
                wrapMode: Text.WordWrap
            }

            Text {
                Layout.fillWidth: true
                text: "Client identity:"
                font.family: "Maple Mono"
                font.pixelSize: Math.round(12 * scaleFactor)
                color: "#444444"
            }

            Text {
                Layout.fillWidth: true
                text: pageInfoDialog.clientFingerprint !== ""
                      ? ((pageInfoDialog.clientSubject !== "" ? pageInfoDialog.clientSubject : "associated certificate")
                         + "\n" + pageInfoDialog.clientFingerprint.substring(0, 32) + "…")
                      : "None associated with this host."
                font.family: "Maple Mono"
                font.pixelSize: Math.round(11 * scaleFactor)
                color: "#000000"
                wrapMode: Text.WrapAnywhere
            }

            Text {
                Layout.fillWidth: true
                visible: pageInfoDialog.pageUrl.indexOf("gemini://") === 0
                text: pageInfoDialog.subscribed
                      ? "Subscribed as " + pageInfoDialog.feedTypeLabel() + "."
                      : "Not subscribed to this page."
                font.family: "Maple Mono"
                font.pixelSize: Math.round(12 * scaleFactor)
                color: "#000000"
                wrapMode: Text.WordWrap
            }

            RowLayout {
                Layout.fillWidth: true
                spacing: Math.round(10 * scaleFactor)

                Button {
                    Layout.fillWidth: true
                    Layout.preferredHeight: 36 * scaleFactor
                    visible: pageInfoDialog.pageUrl.indexOf("gemini://") === 0 && !pageInfoDialog.subscribed
                    text: "Subscribe..."
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(13 * scaleFactor)
                    padding: 10 * scaleFactor
                    background: Rectangle {
                        color: "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                        radius: 6
                    }
                    onClicked: pageInfoDialog.subscribeRequested()
                }

                Button {
                    Layout.fillWidth: true
                    Layout.preferredHeight: 36 * scaleFactor
                    visible: pageInfoDialog.subscribed
                    text: "Unsubscribe"
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(13 * scaleFactor)
                    padding: 10 * scaleFactor
                    background: Rectangle {
                        color: "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                        radius: 6
                    }
                    onClicked: pageInfoDialog.unsubscribeRequested()
                }

                Button {
                    Layout.fillWidth: true
                    Layout.preferredHeight: 36 * scaleFactor
                    visible: pageInfoDialog.fingerprint !== ""
                    text: "Forget certificate"
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(13 * scaleFactor)
                    padding: 10 * scaleFactor
                    background: Rectangle {
                        color: "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                        radius: 6
                    }
                    onClicked: pageInfoDialog.forgetCertificate(pageInfoDialog.host)
                }

                Button {
                    Layout.fillWidth: true
                    Layout.preferredHeight: 36 * scaleFactor
                    visible: pageInfoDialog.bypassed
                    text: "Remove bypass"
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(13 * scaleFactor)
                    padding: 10 * scaleFactor
                    background: Rectangle {
                        color: "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                        radius: 6
                    }
                    onClicked: pageInfoDialog.removeBypass(pageInfoDialog.host)
                }

                Button {
                    Layout.fillWidth: true
                    Layout.preferredHeight: 36 * scaleFactor
                    text: "Close"
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(13 * scaleFactor)
                    padding: 10 * scaleFactor
                    background: Rectangle {
                        color: "#000000"
                        border.color: "#000000"
                        border.width: 2
                        radius: 6
                    }
                    contentItem: Text {
                        text: "Close"
                        font.family: "Maple Mono"
                        font.pixelSize: Math.round(13 * scaleFactor)
                        color: "#ffffff"
                        horizontalAlignment: Text.AlignHCenter
                        verticalAlignment: Text.AlignVCenter
                    }
                    onClicked: pageInfoDialog.visible = false
                }
            }
        }
    }

    // Click outside to dismiss
    MouseArea {
        anchors.fill: parent
        onClicked: {
            var clickX = mouseX
            var clickY = mouseY
            var dialogLeft = dialogRect.x
            var dialogRight = dialogRect.x + dialogRect.width
            var dialogTop = dialogRect.y
            var dialogBottom = dialogRect.y + dialogRect.height

            if (clickX < dialogLeft || clickX > dialogRight ||
                clickY < dialogTop || clickY > dialogBottom) {
                pageInfoDialog.visible = false
            }
        }
    }
}
