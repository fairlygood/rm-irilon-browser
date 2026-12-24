import QtQuick 2.15
import QtQuick.Controls 2.15

// One bookmark row: tap the title area to open, tap the bin to delete.
Rectangle {
    id: bookmarkItem
    width: parent ? parent.width : 0
    height: 64 * scaleFactor
    color: "#ffffff"
    border.color: "#000000"
    border.width: 1
    radius: 4 * scaleFactor

    property real scaleFactor: 2
    property string bookmarkTitle: ""
    property string bookmarkUrl: ""

    signal openClicked(string url)
    signal deleteClicked(string url)

    MouseArea {
        anchors.left: parent.left
        anchors.top: parent.top
        anchors.bottom: parent.bottom
        anchors.right: deleteButton.left
        onClicked: bookmarkItem.openClicked(bookmarkItem.bookmarkUrl)

        Column {
            anchors.left: parent.left
            anchors.leftMargin: 16 * scaleFactor
            anchors.right: parent.right
            anchors.rightMargin: 10 * scaleFactor
            anchors.verticalCenter: parent.verticalCenter
            spacing: 3 * scaleFactor

            Text {
                width: parent.width
                elide: Text.ElideRight
                text: bookmarkTitle || "Untitled"
                font.family: "Maple Mono"
                font.pixelSize: Math.round(14 * scaleFactor)
                font.bold: true
                color: "#000000"
            }

            Text {
                width: parent.width
                elide: Text.ElideRight
                text: bookmarkUrl
                font.family: "Maple Mono"
                font.pixelSize: Math.round(11 * scaleFactor)
                color: "#555555"
            }
        }
    }

    Rectangle {
        id: deleteButton
        width: 38 * scaleFactor
        height: 38 * scaleFactor
        anchors.right: parent.right
        anchors.rightMargin: 10 * scaleFactor
        anchors.verticalCenter: parent.verticalCenter
        color: "#ffffff"
        border.color: "#000000"
        border.width: 1
        radius: 4 * scaleFactor

        Image {
            anchors.centerIn: parent
            width: 16 * scaleFactor
            height: 16 * scaleFactor
            source: "qrc:/ui/trash.svg"
            fillMode: Image.PreserveAspectFit
            opacity: 0.75
        }

        MouseArea {
            anchors.fill: parent
            onClicked: bookmarkItem.deleteClicked(bookmarkItem.bookmarkUrl)
        }
    }
}
