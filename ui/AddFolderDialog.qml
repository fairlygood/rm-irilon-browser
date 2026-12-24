import QtQuick 2.15
import QtQuick.Controls 2.15
import QtQuick.Layouts 1.15

Rectangle {
    id: addFolderDialog
    width: parent.width
    height: parent.height
    color: "transparent"
    visible: false
    z: 100

    property real scaleFactor: 2
    property int selectedParent: 0

    signal createRequested(var payload)

    ListModel { id: folderModel }

    function isFolderRecord(b) {
        return b.isFolder === true || !b.url
    }

    function buildFolderOptions(all) {
        folderModel.clear()
        folderModel.append({"optId": 0, "optTitle": "Top level", "optDepth": 0})
        if (!all) return
        var byId = {}
        var children = {}
        var i
        for (i = 0; i < all.length; i++) {
            if (all[i].id) byId[String(all[i].id)] = all[i]
        }
        for (i = 0; i < all.length; i++) {
            var b = all[i]
            if (!isFolderRecord(b)) continue
            var pid = 0
            if (b.parent && byId[String(b.parent)] && String(b.parent) !== String(b.id))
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

    function openFor(allBookmarks) {
        selectedParent = 0
        nameField.text = ""
        buildFolderOptions(allBookmarks || [])
        visible = true
    }

    MouseArea {
        anchors.fill: parent
        onClicked: {
            if (mouseX < dialogRect.x || mouseX > dialogRect.x + dialogRect.width ||
                mouseY < dialogRect.y || mouseY > dialogRect.y + dialogRect.height) {
                addFolderDialog.visible = false
            }
        }
    }

    Rectangle {
        id: dialogRect
        z: 1
        width: Math.min(parent.width * 0.9, 480 * scaleFactor)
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
                text: "New folder"
                font.family: "Maple Mono"
                font.pixelSize: Math.round(16 * scaleFactor)
                font.bold: true
                color: "#000000"
            }

            Text {
                text: "Name"
                font.family: "Maple Mono"
                font.pixelSize: Math.round(12 * scaleFactor)
                color: "#444444"
            }

            TextField {
                id: nameField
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
                onAccepted: nameField.focus = false
            }

            Text {
                text: "Location"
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
                            color: model.optId === addFolderDialog.selectedParent ? "#e0e0e0" : "#ffffff"
                            border.color: "#000000"
                            border.width: 1
                            radius: 4 * scaleFactor

                            Text {
                                anchors.left: parent.left
                                anchors.leftMargin: (12 + model.optDepth * 20) * addFolderDialog.scaleFactor
                                anchors.right: parent.right
                                anchors.rightMargin: 10 * addFolderDialog.scaleFactor
                                anchors.verticalCenter: parent.verticalCenter
                                elide: Text.ElideRight
                                text: model.optTitle
                                font.family: "Maple Mono"
                                font.pixelSize: Math.round(13 * addFolderDialog.scaleFactor)
                                color: "#000000"
                            }

                            MouseArea {
                                anchors.fill: parent
                                onClicked: addFolderDialog.selectedParent = model.optId
                            }
                        }
                    }
                }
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
                    onClicked: addFolderDialog.visible = false
                }

                Button {
                    id: createButton
                    enabled: nameField.text.trim().length > 0
                    opacity: enabled ? 1.0 : 0.4
                    text: "Create"
                    font.family: "Maple Mono"
                    font.pixelSize: Math.round(13 * scaleFactor)
                    padding: 10 * scaleFactor
                    leftPadding: 20 * scaleFactor
                    rightPadding: 20 * scaleFactor
                    implicitHeight: 36 * scaleFactor
                    background: Rectangle {
                        color: createButton.pressed ? "#000000" : "#ffffff"
                        border.color: "#000000"
                        border.width: 2
                        radius: 4 * scaleFactor
                    }
                    contentItem: Text {
                        text: createButton.text
                        font: createButton.font
                        color: createButton.pressed ? "#ffffff" : "#000000"
                        horizontalAlignment: Text.AlignHCenter
                        verticalAlignment: Text.AlignVCenter
                    }
                    onClicked: {
                        addFolderDialog.visible = false
                        addFolderDialog.createRequested({
                            "title": nameField.text.trim(),
                            "parent": addFolderDialog.selectedParent
                        })
                    }
                }
            }
        }
    }
}
