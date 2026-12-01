// 示例插件：演示通过插件 SDK 实现 echo 命令、多段回复与群管理动作。
package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/plumebot/plumebot-sdk/plugin"
)

type example struct{}

func (e *example) Execute(_ context.Context, req plugin.PluginRequest) (plugin.PluginResult, error) {
	if req.Command != "echo" {
		return plugin.PluginResult{}, fmt.Errorf("unknown command: %s", req.Command)
	}
	return plugin.PluginResult{
		Reply: &plugin.Reply{
			Quote: true,
			At:    "sender",
			Segments: []plugin.Segment{
				{Kind: plugin.SegmentKindText, Text: "echo: " + strings.Join(req.Args, " ")},
				{Kind: plugin.SegmentKindImage, Image: &plugin.ImageRef{Source: plugin.ImageSourcePath, Value: "plugins/example/cache.png"}},
			},
		},
		Actions: []plugin.GroupAction{
			{Op: plugin.GroupOpMute, Target: req.Session.UserID, Duration: 60},
		},
	}, nil
}

func main() {
	plugin.Serve(&example{})
}
