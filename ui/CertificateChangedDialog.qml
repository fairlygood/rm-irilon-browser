import QtQuick 2.15
import QtQuick.Controls 2.15
import QtQuick.Layouts 1.15

Rectangle {
    id: certificateChangedDialog
    width: parent.width
    height: parent.height
    color: "transparent"
    visible: false
    z: 100

    // Properties
    property string changedUrl: ""
    property string host: ""
    property string oldFingerprint: ""
    property string newFingerprint: ""
    property real scaleFactor: 2

    // Signals
    signal close()
    signal trustNew(string url, string fingerprint)

    function unloading() {
    }

    // Semi-transparent background
    Rectangle {
        anchors.fill: parent
        color: "transparent"  // no dimming (e-ink ghosting)
    }

    // Modal dialog centered
    Rectangle {
        id: dialogRect
        z: 1
        width: Math.min(parent.width * 0.85, 440 * scaleFactor)
        height: dialogLayout.implicitHeight + Math.round(40 * scaleFactor)
        x: (parent.width - width) / 2
        y: (parent.height - height) / 2
        color: "#ffffff"
        border.color: "#000000"
        border.width: 2
        radius: 8 * scaleFactor

        ColumnLayout {
            id: dialogLayout
            anchors.fill: parent
            anchors.margins: Math.round(20 * scaleFactor)
            spacing: Math.round(12 * scaleFactor)

            Text {
                Layout.fillWidth: true
                text: "The certificate for " + (host || changedUrl) + " has changed since it was first seen."
                font.family: "Maple Mono"
                font.pixelSize: Math.round(14 * scaleFactor)
                color: "#000000"
                wrapMode: Text.WordWrap
            }

            Text {
                Layout.fillWidth: true
                text: "Previous: " + oldFingerprint
                font.family: "Maple Mono"
                font.pixelSize: Math.round(11 * scaleFactor)
                color: "#444444"
                wrapMode: Text.WrapAnywhere
            }

            Text {
                Layout.fillWidth: true
                text: "Now: " + newFingerprint
                font.family: "Maple Mono"
                font.pixelSize: Math.round(11 * scaleFactor)
                color: "#444444"
                wrapMode: Text.WrapAnywhere
            }

            Item { Layout.fillHeight: true }

            RowLayout {
                Layout.fillWidth: true
                spacing: Math.round(10 * scaleFactor)

                Button {
                    Layout.fillWidth: true
                    Layout.preferredHeight: 36 * scaleFactor
                    text: "Cancel"
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(14 * scaleFactor)
                    padding: 10 * scaleFactor
                    background: Rectangle {
                        color: "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                        radius: 6
                    }
                    onClicked: {
                        certificateChangedDialog.visible = false
                    }
                }

                Button {
                    Layout.fillWidth: true
                    Layout.preferredHeight: 36 * scaleFactor
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(14 * scaleFactor)
                    padding: 10 * scaleFactor
                    background: Rectangle {
                        color: "#000000"
                        border.color: "#000000"
                        border.width: 2
                        radius: 6
                    }
                    contentItem: Text {
                        text: "Trust new"
                        font.family: "Maple Mono"
                        font.pixelSize: Math.round(14 * scaleFactor)
                        color: "#ffffff"
                        horizontalAlignment: Text.AlignHCenter
                        verticalAlignment: Text.AlignVCenter
                    }
                    onClicked: {
                        trustNew(changedUrl, newFingerprint)
                        certificateChangedDialog.visible = false
                    }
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
                certificateChangedDialog.visible = false
            }
        }
    }
}
