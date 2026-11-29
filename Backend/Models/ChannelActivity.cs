namespace Backend.Models;

public class ChannelActivity
{
    public string Name { get; set; }
    public string Id { get; set; }
    public int MessageCount { get; set; }
    
    public ChannelActivity(string name, string id, int count)
    {
        Name = name;
        MessageCount = count;
        Id = id;
    }
}