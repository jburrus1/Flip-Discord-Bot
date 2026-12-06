namespace Frontend.Models;

public class ChannelActivity
{
    public string Name { get; set; }
    public string Id { get; set; }
    public int MessageCount { get; set; }
    
    public ChannelActivity(string name, string id, int messageCount)
    {
        Name = name;
        MessageCount = messageCount;
        Id = id;
    }
}