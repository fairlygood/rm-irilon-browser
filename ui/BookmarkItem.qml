import QtQuick 2.15
import QtQuick.Controls 2.15

// One bookmark row: tap the title area to open (or expand/collapse a folder),
// tap the bin to delete. depth indents children inside folders.
Rectangle {
    id: bookmarkItem
    width: parent ? parent.width : 0
    height: isFolder ? 52 * scaleFactor : (bookmarkUrl.length > 0 ? 64 : 48) * scaleFactor
    color: isFolder ? "#f0f0f0" : "#ffffff"
    border.color: "#000000"
    border.width: 1
    radius: 4 * scaleFactor

    property real scaleFactor: 2
    property int depth: 0
    property int bookmarkId: 0
    property string bookmarkTitle: ""
    property string bookmarkUrl: ""
    property bool isFolder: false
    property bool expanded: false
    property int childCount: 0
    property string folderKey: ""

    signal openClicked(string url)
    signal deleteClicked(string ref)
    signal toggleClicked(string key)

    MouseArea {
        anchors.left: parent.left
        anchors.top: parent.top
        anchors.bottom: parent.bottom
        anchors.right: deleteButton.left
        onClicked: {
            if (bookmarkItem.isFolder)
                bookmarkItem.toggleClicked(bookmarkItem.folderKey)
            else
                bookmarkItem.openClicked(bookmarkItem.bookmarkUrl)
        }

        Row {
            anchors.left: parent.left
            anchors.leftMargin: (16 + bookmarkItem.depth * 22) * scaleFactor
            anchors.right: parent.right
            anchors.rightMargin: 10 * scaleFactor
            anchors.verticalCenter: parent.verticalCenter
            spacing: 8 * scaleFactor

            Image {
                visible: bookmarkItem.isFolder
                width: 14 * scaleFactor
                height: 14 * scaleFactor
                anchors.verticalCenter: parent.verticalCenter
                source: "qrc:/ui/arrow-right.svg"
                fillMode: Image.PreserveAspectFit
                opacity: 0.8
                rotation: bookmarkItem.expanded ? 90 : 0
            }

            Column {
                width: parent.width - (30 * scaleFactor)
                anchors.verticalCenter: parent.verticalCenter
                spacing: 2 * scaleFactor

                Text {
                    width: parent.width
                    elide: Text.ElideRight
                    text: bookmarkTitle || (bookmarkItem.isFolder ? "Folder" : "Untitled")
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round((bookmarkItem.isFolder ? 14 : 13) * scaleFactor)
                    font.bold: bookmarkItem.isFolder || bookmarkItem.depth === 0
                    color: "#000000"
                }

                Text {
                    visible: text.length > 0
                    width: parent.width
                    elide: Text.ElideRight
                    text: bookmarkItem.isFolder
                          ? (bookmarkItem.childCount + (bookmarkItem.childCount === 1 ? " item" : " items") + " · " + (bookmarkItem.expanded ? "tap to collapse" : "tap to open"))
                          : bookmarkItem.bookmarkUrl
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(11 * scaleFactor)
                    color: "#555555"
                }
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
            onClicked: {
                if (bookmarkItem.isFolder)
                    bookmarkItem.deleteClicked(JSON.stringify({"id": bookmarkItem.bookmarkId}))
                else
                    bookmarkItem.deleteClicked(bookmarkItem.bookmarkUrl)
            }
        }
    }
}
