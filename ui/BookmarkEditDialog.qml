import QtQuick 2.15
import QtQuick.Controls 2.15
import QtQuick.Layouts 1.15

Rectangle {
    id: editDialog
    width: parent.width
    height: parent.height
    color: "transparent"
    visible: false
    z: 100

    property real scaleFactor: 2
    property int bookmarkId: 0
    property string originalTitle: ""
    property string bookmarkUrl: ""
    property bool isFolder: false
    property int originalParent: 0
    property int childCount: 0
    property int selectedParent: 0
    property bool confirmDelete: false

    signal saveRequested(var payload)
    signal deleteRequested(var payload)
    signal close()

    ListModel { id: folderModel }

    function isFolderRecord(b) {
        return b.isFolder === true || !b.url
    }

    function collectExcluded(all, rootId) {
        var excluded = {}
        if (!rootId) return excluded
        excluded[rootId] = true
        var changed = true
        while (changed) {
            changed = false
            for (var i = 0; i < all.length; i++) {
                var b = all[i]
                if (b.parent && excluded[b.parent] && !excluded[b.id]) {
                    excluded[b.id] = true
                    changed = true
                }
            }
        }
        return excluded
    }

    function buildFolderOptions(all, rootId) {
        folderModel.clear()
        folderModel.append({"optId": 0, "optTitle": "Top level", "optDepth": 0})
        if (!all) return
        var excluded = collectExcluded(all, rootId)
        var byId = {}
        var children = {}
        var i
        for (i = 0; i < all.length; i++) {
            if (all[i].id) byId[String(all[i].id)] = all[i]
        }
        for (i = 0; i < all.length; i++) {
            var b = all[i]
            if (!isFolderRecord(b) || excluded[b.id]) continue
            var pid = 0
            if (b.parent && byId[String(b.parent)] && !excluded[b.parent] && String(b.parent) !== String(b.id))
                pid = b.parent
            var key = String(pid)
            if (!children[key]) children[key] = []
            children[key].push(b)
        }
        for (var k in children) {
            children[k].sort(function(a, c) {
                var ao = a.order || 0, co = c.order || 0
                if (ao !== co) return ao - co
                return String(a.title || "").toLowerCase().localeCompare(String(c.title || "").toLowerCase())
            })
        }
        appendFolderLevel(children, 0, 1)
    }

    function appendFolderLevel(children, parentKey, depth) {
        var list = children[String(parentKey)] || []
        for (var i = 0; i < list.length; i++) {
            var f = list[i]
            folderModel.append({
                "optId": f.id,
                "optTitle": f.title || "Folder",
                "optDepth": depth
            })
            appendFolderLevel(children, String(f.id), depth + 1)
        }
    }

    function openFor(bookmark, allBookmarks) {
        bookmarkId = bookmark.id || 0
        originalTitle = bookmark.title || ""
        bookmarkUrl = bookmark.url || ""
        isFolder = bookmark.isFolder === true || !bookmark.url
        originalParent = bookmark.parent || 0
        selectedParent = originalParent
        confirmDelete = false
        titleField.text = originalTitle
        childCount = 0
        if (isFolder && bookmarkId && allBookmarks) {
            for (var i = 0; i < allBookmarks.length; i++) {
                if (allBookmarks[i].parent === bookmarkId) childCount++
            }
        }
        buildFolderOptions(allBookmarks || [], bookmarkId)
        visible = true
    }

    // Click outside to dismiss
    MouseArea {
        anchors.fill: parent
        onClicked: {
            if (mouseX < dialogRect.x || mouseX > dialogRect.x + dialogRect.width ||
                mouseY < dialogRect.y || mouseY > dialogRect.y + dialogRect.height) {
                editDialog.visible = false
            }
        }
    }

    Rectangle {
        id: dialogRect
        z: 1
        width: Math.min(parent.width * 0.9, 520 * scaleFactor)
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
                text: editDialog.isFolder ? "Edit folder" : "Edit bookmark"
                font.family: "Maple Mono"
                font.pixelSize: Math.round(16 * scaleFactor)
                font.bold: true
                color: "#000000"
            }

            Text {
                Layout.fillWidth: true
                visible: editDialog.bookmarkUrl.length > 0
                text: editDialog.bookmarkUrl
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
                Layout.fillWidth: true
                text: (editDialog.isFolder ? "Location" : "Folder")
                font.family: "Maple Mono"
                font.pixelSize: Math.round(12 * scaleFactor)
                color: "#444444"
            }

            ScrollView {
                Layout.fillWidth: true
                Layout.preferredHeight: Math.min(folderModel.count * 42 * scaleFactor, 220 * scaleFactor)
                clip: true

                Column {
                    width: dialogRect.width - 40 * scaleFactor
                    spacing: 4 * scaleFactor

                    Repeater {
                        model: folderModel

                        Rectangle {
                            width: parent.width
                            height: 38 * scaleFactor
                            color: model.optId === editDialog.selectedParent ? "#e0e0e0" : "#ffffff"
                            border.color: "#000000"
                            border.width: 1
                            radius: 4 * scaleFactor

                            Text {
                                anchors.left: parent.left
                                anchors.leftMargin: (12 + model.optDepth * 20) * editDialog.scaleFactor
                                anchors.right: parent.right
                                anchors.rightMargin: 10 * editDialog.scaleFactor
                                anchors.verticalCenter: parent.verticalCenter
                                elide: Text.ElideRight
                                text: model.optTitle
                                font.family: "Maple Mono"
                                font.pixelSize: Math.round(13 * editDialog.scaleFactor)
                                color: "#000000"
                            }

                            MouseArea {
                                anchors.fill: parent
                                onClicked: editDialog.selectedParent = model.optId
                            }
                        }
                    }
                }
            }

            Text {
                Layout.fillWidth: true
                visible: editDialog.isFolder && editDialog.childCount > 0
                text: "Deleting this folder also deletes the " + editDialog.childCount + (editDialog.childCount === 1 ? " item" : " items") + " inside it."
                font.family: "Maple Mono"
                font.pixelSize: Math.round(11 * scaleFactor)
                color: "#555555"
                wrapMode: Text.WordWrap
            }

            RowLayout {
                Layout.fillWidth: true
                spacing: 10 * scaleFactor

                Button {
                    id: deleteButton
                    text: editDialog.confirmDelete ? "Tap again to delete" : "Delete"
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(13 * scaleFactor)
                    padding: 10 * scaleFactor
                    leftPadding: 14 * scaleFactor
                    rightPadding: 14 * scaleFactor
                    implicitHeight: 36 * scaleFactor
                    background: Rectangle {
                        color: deleteButton.pressed ? "#000000" : "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                        radius: 4 * scaleFactor
                    }
                    contentItem: Text {
                        text: deleteButton.text
                        font: deleteButton.font
                        color: deleteButton.pressed ? "#ffffff" : "#000000"
                        horizontalAlignment: Text.AlignHCenter
                        verticalAlignment: Text.AlignVCenter
                    }
                    onClicked: {
                        if (!editDialog.confirmDelete) {
                            editDialog.confirmDelete = true
                        } else {
                            editDialog.visible = false
                            editDialog.deleteRequested({"id": editDialog.bookmarkId})
                        }
                    }
                }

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
                    onClicked: editDialog.visible = false
                }

                Button {
                    id: saveButton
                    enabled: titleField.text.trim().length > 0
                    opacity: enabled ? 1.0 : 0.4
                    text: "Save"
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(13 * scaleFactor)
                    padding: 10 * scaleFactor
                    leftPadding: 20 * scaleFactor
                    rightPadding: 20 * scaleFactor
                    implicitHeight: 36 * scaleFactor
                    background: Rectangle {
                        color: saveButton.pressed ? "#000000" : "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                        radius: 4 * scaleFactor
                    }
                    contentItem: Text {
                        text: saveButton.text
                        font: saveButton.font
                        color: saveButton.pressed ? "#ffffff" : "#000000"
                        horizontalAlignment: Text.AlignHCenter
                        verticalAlignment: Text.AlignVCenter
                    }
                    onClicked: {
                        editDialog.visible = false
                        editDialog.saveRequested({
                            "id": editDialog.bookmarkId,
                            "title": titleField.text.trim(),
                            "parent": editDialog.selectedParent
                        })
                    }
                }
            }
        }
    }
}
