import QtQuick 2.15
import QtQuick.Controls 2.15
import QtQuick.Layouts 1.15

Rectangle {
    id: subscribeDialog
    width: parent.width
    height: parent.height
    color: "transparent"
    visible: false
    z: 100

    property real scaleFactor: 2
    property string pageUrl: ""
    property string selectedType: "gemini"
    property bool ignoreWeb: false

    signal subscribeRequested(var payload)

    function suggestedTitle(url) {
        var m = url && url.match(/^gemini:\/\/([^\/?#]+)(\/[^?#]*)?/i)
        if (!m) return url || ""
        var path = (m[2] || "").replace(/\/+$/, "")
        return m[1] + path
    }

    function openFor(url, currentType) {
        pageUrl = url || ""
        selectedType = (currentType === "headings" || currentType === "tinylog") ? currentType : "gemini"
        ignoreWeb = false
        titleField.text = suggestedTitle(pageUrl)
        visible = true
    }

    function typeButton(text, value) {
        return text
    }

    MouseArea {
        anchors.fill: parent
        onClicked: {
            if (mouseX < dialogRect.x || mouseX > dialogRect.x + dialogRect.width ||
                mouseY < dialogRect.y || mouseY > dialogRect.y + dialogRect.height) {
                subscribeDialog.visible = false
            }
        }
    }

    Rectangle {
        id: dialogRect
        z: 1
        width: Math.min(parent.width * 0.9, 500 * scaleFactor)
        height: dialogLayout.implicitHeight + Math.round(40 * scaleFactor)
        x: (parent.width - width) / 2
        y: Math.max(20 * scaleFactor, (parent.height - height) / 2)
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
            spacing: Math.round(10 * scaleFactor)

            Text {
                Layout.fillWidth: true
                text: "Subscribe to page"
                font.family: "Maple Mono"
                font.pixelSize: Math.round(16 * scaleFactor)
                font.bold: true
                color: "#000000"
            }

            Text {
                Layout.fillWidth: true
                text: subscribeDialog.pageUrl
                font.family: "Maple Mono"
                font.pixelSize: Math.round(11 * scaleFactor)
                color: "#555555"
                wrapMode: Text.WrapAnywhere
            }

            Text {
                text: "Title"
                font.family: "Maple Mono"
                font.pixelSize: Math.round(12 * scaleFactor)
                color: "#444444"
            }

            TextField {
                id: titleField
                Layout.fillWidth: true
                implicitHeight: 40 * scaleFactor
                leftPadding: 10 * scaleFactor
                font.family: "Maple Mono"
                font.pixelSize: Math.round(14 * scaleFactor)
                color: "#000000"
                selectByMouse: true
                background: Rectangle {
                    color: "#ffffff"
                    border.color: "#000000"
                    border.width: 2
                    radius: 4 * scaleFactor
                }
                onAccepted: titleField.focus = false
            }

            Text {
                text: "Feed type"
                font.family: "Maple Mono"
                font.pixelSize: Math.round(12 * scaleFactor)
                color: "#444444"
            }

            RowLayout {
                Layout.fillWidth: true
                spacing: 8 * scaleFactor

                Repeater {
                    model: [
                        {"label": "Gemini feed", "value": "gemini"},
                        {"label": "Headings", "value": "headings"},
                        {"label": "Tinylog", "value": "tinylog"}
                    ]

                    Button {
                        Layout.fillWidth: true
                        implicitHeight: 36 * scaleFactor
                        text: modelData.label
                        font.family: "Maple Mono"
                        font.pixelSize: Math.round(12 * scaleFactor)
                        padding: 8 * scaleFactor
                        background: Rectangle {
                            color: subscribeDialog.selectedType === modelData.value ? "#e0e0e0" : "#ffffff"
                            border.color: "#000000"
                            border.width: 2
                            radius: 4 * scaleFactor
                        }
                        onClicked: subscribeDialog.selectedType = modelData.value
                    }
                }
            }

            Text {
                Layout.fillWidth: true
                text: subscribeDialog.selectedType === "gemini"
                      ? "Gemini feed: dated links on the page (=> url YYYY-MM-DD title)."
                      : subscribeDialog.selectedType === "headings"
                        ? "Headings: every # heading on the page is an entry (single-page gemlog)."
                        : "Tinylog: ## date headings in tinylog format."
                font.family: "Maple Mono"
                font.pixelSize: Math.round(11 * scaleFactor)
                color: "#555555"
                wrapMode: Text.WordWrap
            }

            Button {
                Layout.fillWidth: true
                implicitHeight: 36 * scaleFactor
                text: "Ignore web links: " + (subscribeDialog.ignoreWeb ? "ON" : "OFF")
                font.family: "Maple Mono"
                font.pixelSize: Math.round(12 * scaleFactor)
                padding: 8 * scaleFactor
                background: Rectangle {
                    color: subscribeDialog.ignoreWeb ? "#e0e0e0" : "#ffffff"
                    border.color: "#000000"
                    border.width: 2
                    radius: 4 * scaleFactor
                }
                onClicked: subscribeDialog.ignoreWeb = !subscribeDialog.ignoreWeb
            }

            RowLayout {
                Layout.fillWidth: true
                spacing: 10 * scaleFactor

                Item { Layout.fillWidth: true }

                Button {
                    id: cancelButton
                    text: "Cancel"
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(13 * scaleFactor)
                    padding: 10 * scaleFactor
                    leftPadding: 16 * scaleFactor
                    rightPadding: 16 * scaleFactor
                    implicitHeight: 36 * scaleFactor
                    background: Rectangle {
                        color: cancelButton.pressed ? "#000000" : "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                        radius: 4 * scaleFactor
                    }
                    contentItem: Text {
                        text: cancelButton.text
                        font: cancelButton.font
                        color: cancelButton.pressed ? "#ffffff" : "#000000"
                        horizontalAlignment: Text.AlignHCenter
                        verticalAlignment: Text.AlignVCenter
                    }
                    onClicked: subscribeDialog.visible = false
                }

                Button {
                    id: subscribeButton
                    enabled: titleField.text.trim().length > 0
                    opacity: enabled ? 1.0 : 0.4
                    text: "Subscribe"
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(13 * scaleFactor)
                    padding: 10 * scaleFactor
                    leftPadding: 20 * scaleFactor
                    rightPadding: 20 * scaleFactor
                    implicitHeight: 36 * scaleFactor
                    background: Rectangle {
                        color: subscribeButton.pressed ? "#000000" : "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                        radius: 4 * scaleFactor
                    }
                    contentItem: Text {
                        text: subscribeButton.text
                        font: subscribeButton.font
                        color: subscribeButton.pressed ? "#ffffff" : "#000000"
                        horizontalAlignment: Text.AlignHCenter
                        verticalAlignment: Text.AlignVCenter
                    }
                    onClicked: {
                        subscribeDialog.visible = false
                        subscribeDialog.subscribeRequested({
                            "url": subscribeDialog.pageUrl,
                            "title": titleField.text.trim(),
                            "type": subscribeDialog.selectedType,
                            "ignoreWeb": subscribeDialog.ignoreWeb
                        })
                    }
                }
            }
        }
    }
}
