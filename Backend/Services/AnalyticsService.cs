using Backend.Data;
using Backend.Models;
using Microsoft.EntityFrameworkCore;

namespace Backend.Services;

public class AnalyticsService
{
    private readonly DiscordDbContext _dbContext;

    public AnalyticsService(DiscordDbContext dbContext)
    {
        _dbContext = dbContext;
    }
    
    public async Task<List<MessagesActivity>> GetMessagesActivityAsync(string serverId, DateTime start, DateTime end, string interval)
    {
        var query = _dbContext.Messages.Where(m =>
            m.Channel.ServerId == serverId && m.Timestamp >= start && m.Timestamp < end);
        var activities = new List<MessagesActivity>();
        if (interval == "day")
        {
            var grouped = query.GroupBy(m => m.Timestamp.Date);
            var messageActivities = grouped
                .OrderBy(g => g.Key.Year)
                .ThenBy(g => g.Key.Month)
                .ThenBy(g => g.Key.Day).Select(g => new MessagesActivity(g.Key, g.Count()));
            activities = await messageActivities.ToListAsync();
        }
        else if(interval == "hour")
        {
            var grouped = query.GroupBy(m => new
            {
                m.Timestamp.Year,
                m.Timestamp.Month,
                m.Timestamp.Day,
                m.Timestamp.Hour
            });
            var messageActivities = grouped
                .OrderBy(g => g.Key.Year)
                .ThenBy(g => g.Key.Month)
                .ThenBy(g => g.Key.Day)
                .ThenBy(g => g.Key.Hour)
                .Select(g =>
                    new MessagesActivity(
                        new DateTime(g.Key.Year, g.Key.Month, g.Key.Day, g.Key.Hour, 0, 0, DateTimeKind.Utc),
                        g.Count()));
            activities = await messageActivities.ToListAsync();
        }
        else
        {
            throw new ArgumentException("Invalid interval");
        }
        return FillMissingIntervals(activities, start, end, interval);
    }
    
    public async Task<List<ChannelActivity>> GetChannelActivityAsync(string serverId, DateTime start, DateTime end)
    {
        var query = _dbContext.Messages.Where(m =>
            m.Channel.ServerId == serverId && m.Timestamp >= start && m.Timestamp < end);
        var activities = new List<ChannelActivity>();
        var grouped = query.GroupBy(m => m.Channel).Select(g =>
            new ChannelActivity(
                g.Key.Name,
                g.Key.Id,
                g.Count()));
        activities = await grouped.ToListAsync();
        return FillMissingChannels(activities);
    }

    public async Task<List<UserActivity>> GetUserActivityAsync(string serverId, DateTime start, DateTime end)
    {
        var activities = await _dbContext.Messages
            .Where(m => m.Channel.ServerId == serverId && m.Timestamp >= start && m.Timestamp < end)
            .GroupBy(m => new { m.AuthorId, m.Author.Username })
            .Select(g => new UserActivity(g.Key.Username, g.Key.AuthorId, g.Count()))
            .ToListAsync();

        var members = await _dbContext.ServerMembers
            .Where(m => m.ServerId == serverId)
            .Select(m => new UserActivity(m.User.Username, m.UserId, 0))
            .ToListAsync();

        return activities.UnionBy(members, activity => activity.Id).ToList();
    }
    
    private List<MessagesActivity> FillMissingIntervals(
        List<MessagesActivity> activities,
        DateTime start,
        DateTime end,
        string interval)
    {
        switch (interval)
        {
            case "day":
            case "hour":
                break;
            default:
                throw new ArgumentException("Invalid interval");
        }
        var curTime = new DateTime(start.Year, start.Month, start.Day, interval == "day" ? 0 : start.Hour, 0, 0,
            DateTimeKind.Utc);
        var activitiesDict = activities.ToDictionary(a => a.Timestamp);
        var filled = new List<MessagesActivity>();
        while (curTime < end)
        {
            if (activitiesDict.TryGetValue(curTime, out var curActivity))
            {
                filled.Add(curActivity);
            }
            else
            {
                filled.Add(new MessagesActivity(curTime, 0));
            }
            switch (interval)
            {
                case "day":
                    curTime = curTime.AddDays(1);
                    break;
                case "hour":
                    curTime = curTime.AddHours(1);
                    break;
                default:
                    throw new ArgumentException("Invalid interval");
            }
        }

        return filled;
    }

    private List<ChannelActivity> FillMissingChannels(
        List<ChannelActivity> activities)
    {
        var activitiesDict = activities.ToDictionary(a => a.Id);
        var filled = new List<ChannelActivity>();
        foreach (var channel in _dbContext.Channels)
        {
            if (activitiesDict.TryGetValue(channel.Id, out var curActivity))
            {
                filled.Add(curActivity);
            }
            else
            {
                filled.Add(new ChannelActivity(channel.Name, channel.Id, 0));
            }
        }
        return filled;
    }
}
