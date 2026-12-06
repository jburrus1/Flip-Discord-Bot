namespace Frontend.Models;

public class ActivityCount
{
    public string Name { get; set; }
    public string Id { get; set; }
    public int MessageCount { get; set; }
    
    public ActivityCount(string name, string id, int messageCount)
    {
        Name = name;
        MessageCount = messageCount;
        Id = id;
    }
}
